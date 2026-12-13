"""A Jellyfin server and a Plex server for the contract tests of beam library
(test_beam_library.py), on 127.0.0.1: the parts of each one's HTTP API that Beam uses, in the
shapes they answer in. Each keeps what it was asked (asked), and can be told to misbehave.

  server.say("/Items", 500)              that path answers HTTP 500 from now on
  server.say("/Items", reply=b"<html>")  and this instead of its JSON
  server.say("/Items", cut=True)         and only half of it, then hangs up
  server.say("/Items", redirect=URL)     and sends the request on to URL (code=302, or another)
  server.say("/Items", hold=True)        and doesn't answer until the server is closed

The token a request carries is checked as the real ones do: without it, 401. Plex answers XML
to a request that doesn't ask for JSON.
"""
import http.server
import json
import threading
import urllib.parse

JPEG = b"\xff\xd8\xff\xe0 a picture"
TOKEN = "tok-3f9a1c0d5e7b4a2f"
USER, PASSWORD = "alice", "pw-correct-horse"


class Asked:
    """One request: its method, path, query ({name: value}), headers and body."""

    def __init__(self, h, body):
        u = urllib.parse.urlsplit(h.path)
        self.method, self.path, self.address, self.body = h.command, u.path, h.path, body
        self.query = dict(urllib.parse.parse_qsl(u.query, keep_blank_values=True))
        self.headers = {k.lower(): v for k, v in h.headers.items()}

    def __repr__(self):
        return f"{self.method} {self.address}"


class Server:
    """An HTTP server on a free port of 127.0.0.1; answer(asked) gives (status, JSON or bytes)."""

    def __init__(self):
        self.asked, self.told, self.closing = [], {}, threading.Event()
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def handle_one_request(self):
                try:
                    super().handle_one_request()
                except ConnectionError:   # beam didn't wait for the rest
                    self.close_connection = True

            def do_GET(self):
                asked = Asked(self, self.rfile.read(int(self.headers.get("Content-Length") or 0)))
                outer.asked.append(asked)
                outer.reply(self, asked)

            do_POST = do_GET

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.httpd.daemon_threads = False   # close() waits for the answers under way
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()

    def say(self, path, status=200, **how):
        self.told[path] = {"status": status, **how}

    def reply(self, h, asked):
        how = self.told.get(asked.path, {"status": 200})
        if how.get("hold"):
            self.closing.wait(60)
            return
        status, obj = self.answer(asked)
        if how["status"] != 200:
            status, obj = how["status"], {}
        obj = how.get("reply", obj)
        data = obj if isinstance(obj, bytes) else json.dumps(obj).encode()
        if how.get("redirect"):
            status, data = how.get("code", 302), b""
        h.send_response(status)
        if how.get("redirect"):
            h.send_header("Location", how["redirect"])
        h.send_header("Content-Type", "image/jpeg" if data == JPEG else
                      "application/xml" if data.startswith(b"<?xml") else "application/json")
        h.send_header("Content-Length", str(len(data)))
        h.end_headers()
        h.wfile.write(data[:len(data) // 2] if how.get("cut") else data)
        h.close_connection = h.close_connection or bool(how.get("cut"))

    def paths(self):
        return [a.path for a in self.asked]

    def last(self, path):
        return [a for a in self.asked if a.path == path][-1]

    def close(self):
        self.closing.set()
        self.httpd.shutdown()
        self.httpd.server_close()


def movie(i="m1", **more):
    return {"Id": i, "Name": "Arrival", "Type": "Movie", "ProductionYear": 2016, "RunTimeTicks": 6960 * 10**7,
            "DateCreated": "2024-05-01T12:34:56.1234567Z", "ImageTags": {"Primary": "tag1"},
            "UserData": {"PlaybackPositionTicks": 600 * 10**7},
            "MediaSources": [{"Id": "src" + i, "Container": "mkv", "MediaStreams": [
                {"Type": "Video", "Codec": "h264", "Index": 0},
                {"Type": "Audio", "Codec": "aac", "Index": 1},
                {"Type": "Subtitle", "Codec": "subrip", "Index": 2, "IsTextSubtitleStream": True}]}]} | more


def episode(i, n, show="Severance"):
    return {"Id": i, "Name": f"Episode {n}", "Type": "Episode", "SeriesName": show, "ParentIndexNumber": 1,
            "IndexNumber": n, "SeasonId": "season1", "RunTimeTicks": 3000 * 10**7, "ImageTags": {},
            "MediaSources": [{"Id": "src" + i, "Container": "mp4", "MediaStreams": []}]}


class Jellyfin(Server):
    """Signs alice in (and takes its token as an API key). Its libraries: recent, and found,
    what any search finds; a show's episodes are in episodes, by the show's id."""

    def __init__(self):
        super().__init__()
        self.id, self.name, self.token = "jf-1", "Home", TOKEN
        self.recent = [movie(), episode("e3", 3)]
        # The show, and one of its episodes by its own name too
        self.found = [movie(), {"Id": "series1", "Name": "Severance", "Type": "Series"}, episode("e2", 2)]
        self.episodes = {"series1": [episode(f"e{n}", n) for n in (1, 2, 3)]}

    def answer(self, a):
        if a.path == "/Users/AuthenticateByName":
            if json.loads(a.body) != {"Username": USER, "Pw": PASSWORD}:
                return 401, {}
            return 200, {"AccessToken": self.token, "User": {"Id": "u1", "Name": "Alice"}}
        if f'Token="{self.token}"' not in a.headers.get("authorization", ""):
            return 401, {}
        if a.path == "/System/Info":
            return 200, {"ServerName": self.name, "Id": self.id}
        if a.path == "/Users":
            return 200, [{"Name": "Bob", "Id": "u2"}, {"Name": "Alice", "Id": "u1"}]
        if a.path == "/Sessions/Logout" and a.method == "POST":
            return 204, b""
        if a.path == "/Items":
            items = (self.found if "searchTerm" in a.query else
                     self.episodes.get(a.query["ParentId"], []) if "ParentId" in a.query else self.recent)
            return 200, {"Items": items[:int(a.query.get("Limit", 100))]}
        if a.path.startswith("/Items/") and a.path.endswith("/Images/Primary"):
            return 200, JPEG
        return 404, {}


def plex_movie(**part):
    """As a listing has it; part: what its file's Part has besides, such as the item's Stream."""
    return {"ratingKey": "100", "type": "movie", "title": "Dune", "year": 2021, "duration": 9300000,
            "viewOffset": 120000, "thumb": "/library/metadata/100/thumb/165", "addedAt": 1714566000,
            "Media": [{"container": "mkv", "Part": [{"key": "/library/parts/77/16/file.mkv"} | part]}]}


def plex_episode(key, n):
    return {"ratingKey": key, "type": "episode", "title": f"Chapter {n}", "grandparentTitle": "The Bear",
            "parentIndex": 2, "index": n, "parentRatingKey": "20", "duration": 1800000, "addedAt": 1714570000 + n,
            "Media": [{"container": "avi", "Part": [{"key": f"/library/parts/{key}/1/file.avi"}]}]}


class Plex(Server):
    def __init__(self):
        super().__init__()
        self.id, self.name, self.token = "px-1", "Plexy", TOKEN
        self.sections = [{"key": "1", "type": "movie"}, {"key": "2", "type": "show"}, {"key": "3", "type": "artist"}]
        self.hubs = [{"type": "movie", "Metadata": [plex_movie()]},
                     {"type": "show", "Metadata": [{"ratingKey": "10", "type": "show", "title": "The Bear"}]},
                     {"type": "artist", "Metadata": [{"ratingKey": "9", "type": "artist", "title": "Bear"}]}]
        self.metadata = {"/library/sections/1/all": [plex_movie()],
                         "/library/sections/2/all": [plex_episode("32", 2), plex_episode("31", 1)],
                         # An item by itself has its file's streams; a listing hasn't
                         "/library/metadata/100": [plex_movie(Stream=[{"streamType": 3, "codec": "srt"}])],
                         "/library/metadata/10/allLeaves": [plex_episode("31", 1), plex_episode("32", 2)],
                         "/library/metadata/20/children": [plex_episode("32", 2), plex_episode("33", 3)]}

    def answer(self, a):
        if a.headers.get("x-plex-token") != self.token:
            return 401, b"<html>Unauthorized</html>"
        if a.path == "/photo/:/transcode":
            return 200, JPEG
        what = ({"friendlyName": self.name, "machineIdentifier": self.id} if a.path == "/" else
                {"Directory": self.sections} if a.path == "/library/sections" else
                {"Hub": self.hubs} if a.path == "/hubs/search" else
                {"Metadata": self.metadata[a.path][:int(a.query.get("X-Plex-Container-Size", 100))]}
                if a.path in self.metadata else None)
        if what is None:
            return 404, {}
        if "application/json" not in a.headers.get("accept", ""):
            return 200, b'<?xml version="1.0" encoding="UTF-8"?>\n<MediaContainer size="1"></MediaContainer>\n'
        return 200, {"MediaContainer": what}
