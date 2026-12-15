"""Jellyfin and Plex libraries (library.py), against stub servers on localhost that answer like
each server's HTTP API. Casting from them is beam-core's (core/internal/caster). Nothing here
reaches a real server or TV."""

import contextlib
import http.server
import io
import json
import os
import pathlib
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))

import library  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

TOKEN = "tok-3f9a1c0d5e7b4a2f"
PASSWORD = "pw-correct-horse"
SPACED_PASSWORD = " pw with spaces "  # a password is sent as typed
SERVER_IDS = {"jellyfin": "jf-1", "plex": "px-1"}  # what each stub says it is; a test may change it
SLOW_IMAGES = {"seconds": 0}
JPEG = b"\xff\xd8\xff\xe0fake-jpeg"
SRT = b"1\n00:00:01,000 --> 00:00:02,000\nHello\n"


def jf_movie(i="m1", container="mkv", vcodec="h264", acodec="aac", depth=8):
    return {"Id": i, "Name": "Arrival", "Type": "Movie", "ProductionYear": 2016, "RunTimeTicks": 6960 * 10**7,
            "DateCreated": "1970-01-01T00:02:00.0000000Z",
            "ImageTags": {"Primary": "tag1"}, "UserData": {"PlaybackPositionTicks": 600 * 10**7},
            "MediaSources": [{"Id": "src" + i, "Container": container, "MediaStreams": [
                {"Type": "Video", "Codec": vcodec, "BitDepth": depth, "Index": 0, "Width": 3840, "Height": 1600,
                 "AverageFrameRate": 23.976},
                {"Type": "Audio", "Codec": acodec, "Index": 1, "IsDefault": True},
                {"Type": "Subtitle", "Codec": "subrip", "Index": 2, "IsExternal": False, "IsTextSubtitleStream": True},
                {"Type": "Subtitle", "Codec": "srt", "Index": 3, "IsExternal": True, "IsTextSubtitleStream": True}]}]}


def jf_episode(i, n):
    return {"Id": i, "Name": f"Episode {n}", "Type": "Episode", "SeriesName": "Severance", "ParentIndexNumber": 1,
            "IndexNumber": n, "SeasonId": "season1", "RunTimeTicks": 3000 * 10**7, "ImageTags": {},
            "MediaSources": [{"Id": "src" + i, "Container": "mp4", "MediaStreams": [
                {"Type": "Video", "Codec": "hevc", "Index": 0}, {"Type": "Audio", "Codec": "eac3", "Index": 1}]}]}


class StubServer:
    """A threaded HTTP server on localhost; `handle(handler)` answers each request."""

    def __init__(self, handle):
        stub = self
        self.requests = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                stub.requests.append(("GET", self.path, dict(self.headers)))
                handle(self)

            def do_HEAD(self):
                stub.requests.append(("HEAD", self.path, dict(self.headers)))
                handle(self)

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                stub.requests.append(("POST", self.path, dict(self.headers), body))
                self.body = body
                handle(self)

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.httpd.daemon_threads = True
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


def reply(h, obj, status=200, ctype="application/json"):
    data = obj if isinstance(obj, bytes) else json.dumps(obj).encode()
    h.send_response(status)
    h.send_header("Content-Type", ctype)
    h.send_header("Content-Length", str(len(data)))
    h.end_headers()
    h.wfile.write(data)


def jellyfin(h):
    u = urllib.parse.urlsplit(h.path)
    q = {k: v[0] for k, v in urllib.parse.parse_qs(u.query).items()}
    if u.path == "/Users/AuthenticateByName":
        body = json.loads(h.body)
        if body.get("Username") == "alice" and body.get("Pw") in (PASSWORD, SPACED_PASSWORD):
            return reply(h, {"AccessToken": TOKEN, "User": {"Id": "u1"}})
        return reply(h, {}, 401)
    if f'Token="{TOKEN}"' not in (h.headers.get("Authorization") or ""):
        return reply(h, {}, 401)
    if u.path == "/System/Info":
        return reply(h, {"ServerName": "Home", "Id": SERVER_IDS["jellyfin"]})
    if u.path == "/Users":
        return reply(h, [{"Name": "Alice", "Id": "u1"}])
    if u.path == "/Sessions/Logout":
        return reply(h, b"", 204)
    if u.path == "/Items":
        if q.get("Ids") == "m1":
            items = [jf_movie()]
        elif q.get("Ids") == "e2":
            items = [jf_episode("e2", 2)]
        elif q.get("Ids"):
            items = []
        elif q.get("ParentId") in ("series1", "season1"):
            items = [jf_episode("e1", 1), jf_episode("e2", 2), jf_episode("e3", 3)]
        elif "searchTerm" in q:
            # the show, and one of its episodes by name too
            items = [jf_movie(), {"Id": "series1", "Name": "Severance", "Type": "Series"}, jf_episode("e2", 2)]
        else:
            items = [jf_episode("e3", 3), jf_movie()]
        return reply(h, {"Items": items, "TotalRecordCount": len(items)})
    if u.path.startswith("/Items/") and u.path.endswith("/Images/Primary"):
        time.sleep(SLOW_IMAGES["seconds"])
        return reply(h, JPEG, ctype="image/jpeg")
    if u.path == "/Videos/m1/srcm1/Subtitles/3/0/Stream.srt":
        return reply(h, SRT, ctype="text/plain")
    return reply(h, {}, 404)


def plex_movie(details=False):
    part = {"key": "/library/parts/77/1600000000/file.mkv", "container": "mkv"}
    if details:
        part["Stream"] = [{"streamType": 1, "codec": "hevc", "bitDepth": 10, "frameRate": 23.976},
                          {"streamType": 2, "codec": "eac3"},
                          {"streamType": 3, "codec": "srt", "key": "/library/streams/5", "selected": True}]
    return {"ratingKey": "100", "type": "movie", "title": "Dune", "year": 2021, "duration": 9300000,
            "viewOffset": 120000, "thumb": "/library/metadata/100/thumb/1650000000", "addedAt": 50,
            "Media": [{"container": "mkv", "videoCodec": "hevc", "audioCodec": "eac3", "width": 1920, "height": 1080,
                       "Part": [part]}]}


def plex_episode(key, n):
    return {"ratingKey": key, "type": "episode", "title": f"Chapter {n}", "grandparentTitle": "The Bear",
            "parentIndex": 2, "index": n, "parentRatingKey": "20", "duration": 1800000, "addedAt": 100 + n,
            "Media": [{"container": "avi", "videoCodec": "mpeg4", "audioCodec": "mp3",
                       "Part": [{"key": f"/library/parts/{key}/1/file.avi"}]}]}


def plex(h):
    u = urllib.parse.urlsplit(h.path)
    if h.headers.get("X-Plex-Token") != TOKEN:
        return reply(h, b"<html>Unauthorized</html>", 401, "text/html")
    mc = lambda **kw: reply(h, {"MediaContainer": kw})  # noqa: E731
    if u.path == "/":
        return mc(friendlyName="Plexy", machineIdentifier=SERVER_IDS["plex"])
    if u.path == "/library/sections":
        return mc(Directory=[{"key": "1", "type": "movie"}, {"key": "2", "type": "show"}, {"key": "3", "type": "artist"}])
    if u.path == "/library/sections/1/all":
        return mc(Metadata=[plex_movie()])
    if u.path == "/library/sections/2/all":
        return mc(Metadata=[plex_episode("31", 1)])
    if u.path == "/hubs/search" and "query=directory" in u.query:  # a show as a Directory entry
        return mc(Hub=[{"type": "show", "Directory": [{"type": "show", "title": "The Bear",
                                                        "key": "/library/metadata/10/children"}]}])
    if u.path == "/library/metadata/200":  # a movie in two files
        two = plex_movie()
        two["Media"][0]["Part"] = [{"key": "/library/parts/200/1/a.mkv"}, {"key": "/library/parts/200/2/b.mkv"}]
        return mc(Metadata=[two])
    if u.path == "/hubs/search":
        return mc(Hub=[{"type": "movie", "Metadata": [plex_movie()]},
                       {"type": "show", "Metadata": [{"ratingKey": "10", "type": "show", "title": "The Bear"}]},
                       {"type": "artist", "Metadata": [{"ratingKey": "9", "type": "artist"}]}])
    if u.path == "/library/metadata/10/allLeaves":
        return mc(Metadata=[plex_episode("31", 1), plex_episode("32", 2)])
    if u.path == "/library/metadata/20/children":
        return mc(Metadata=[plex_episode("31", 1), plex_episode("32", 2), plex_episode("33", 3)])
    if u.path == "/library/metadata/100":
        return mc(Metadata=[plex_movie(details=True)])
    if u.path == "/library/metadata/32":
        return mc(Metadata=[plex_episode("32", 2)])
    if u.path == "/photo/:/transcode":
        return reply(h, JPEG, ctype="image/jpeg")
    if u.path == "/library/parts/32/1/file.avi":
        data, rng = b"AVIDATA", h.headers.get("Range")
        if rng:
            start, end = (int(x) for x in rng.split("=")[1].split("-"))
            h.send_response(206)
            h.send_header("Content-Range", f"bytes {start}-{end}/{len(data)}")
            data = data[start:end + 1]
        else:
            h.send_response(200)
        h.send_header("Content-Type", "video/x-msvideo")
        h.send_header("Content-Length", str(len(data)))
        h.end_headers()
        h.wfile.write(data)
        return None
    if u.path == "/library/streams/5":
        return reply(h, SRT, ctype="text/plain")
    return reply(h, {}, 404)


class LibraryTestCase(unittest.TestCase):
    """A scratch config, state and cache, and both stub servers."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.root = root
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": str(root / "config"),
                                                "XDG_STATE_HOME": str(root / "state"),
                                                "XDG_CACHE_HOME": str(root / "cache")})
        self.env.start()
        self.addCleanup(SERVER_IDS.update, dict(SERVER_IDS))
        self.addCleanup(SLOW_IMAGES.update, dict(SLOW_IMAGES))
        self.jf, self.px = StubServer(jellyfin), StubServer(plex)

    def tearDown(self):
        self.jf.close()
        self.px.close()
        self.env.stop()
        self.tmp.cleanup()

    def run_main(self, *args, stdin=""):
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(sys, "stdin", io.StringIO(stdin)), contextlib.redirect_stdout(out), \
                contextlib.redirect_stderr(err):
            rc = library.main(list(args))
        text = out.getvalue() + err.getvalue()
        for secret in (TOKEN, PASSWORD):
            self.assertNotIn(secret, text)
        return rc, out.getvalue(), err.getvalue()

    def add_both(self):
        self.assertEqual(self.run_main("add", "jellyfin", self.jf.url, "--name", "jf", stdin=f"alice\n{PASSWORD}\n")[0], 0)
        self.assertEqual(self.run_main("add", "plex", self.px.url + "/", "--name", "px", stdin=TOKEN + "\n")[0], 0)


class SetupTests(LibraryTestCase):
    def test_jellyfin_password_sign_in_keeps_only_the_token(self):
        rc, out, _ = self.run_main("add", "jellyfin", self.jf.url, stdin=f"alice\n{PASSWORD}\n")
        self.assertEqual(rc, 0)
        self.assertIn("added Home as the library jellyfin", out)
        key = library.token_file("jellyfin")
        self.assertEqual(library.read_token("jellyfin", self.jf.url), TOKEN)
        self.assertEqual(stat.S_IMODE(key.stat().st_mode), 0o600)
        conf = tvcommon.config_file().read_text()
        self.assertIn(f"BEAM_LIBRARY_jellyfin='jellyfin {self.jf.url} user=u1 server=jf-1'", conf)
        self.assertNotIn(TOKEN, conf)
        saved = "".join(p.read_text(errors="ignore") for p in self.root.rglob("*") if p.is_file())
        self.assertNotIn(PASSWORD, saved)
        sent = [r for r in self.jf.requests if r[1] == "/Users/AuthenticateByName"][0]
        self.assertEqual(json.loads(sent[3]), {"Username": "alice", "Pw": PASSWORD})

    def test_a_password_keeps_its_spaces(self):
        rc, _, err = self.run_main("add", "jellyfin", self.jf.url, "--user", "alice", stdin=SPACED_PASSWORD + "\n")
        self.assertEqual(rc, 0, err)
        sent = [r for r in self.jf.requests if r[1] == "/Users/AuthenticateByName"][0]
        self.assertEqual(json.loads(sent[3])["Pw"], SPACED_PASSWORD)

    def test_a_token_is_only_for_the_address_it_was_saved_with(self):
        # Replacing a library writes the token and the address separately; a reader in between
        # must not send one server's token to the other
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        library.save_token("px", "http://192.168.1.99:32400", "new-token")
        self.assertEqual(library.read_token("px", self.px.url), "")
        before = len(self.px.requests)
        rc, _, err = self.run_main("recent", "--library", "px")
        self.assertEqual(rc, 1)
        self.assertIn("no token for the library px", err)
        self.assertEqual(len(self.px.requests), before)  # nothing was sent

    def test_readding_a_name_for_another_server_forgets_its_places(self):
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        positions = self.root / "state" / "cast" / "positions.json"
        tvcommon.write_json(positions, {"library:px:32": {"pos": 900, "dur": 1800}, "/v/a.mkv": {"pos": 60, "dur": 0}})
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        self.assertIn("library:px:32", tvcommon.read_json(positions))  # the same server: kept
        SERVER_IDS["plex"] = "px-2"
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        self.assertEqual(tvcommon.read_json(positions), {"/v/a.mkv": {"pos": 60, "dur": 0}})
        self.assertEqual(stat.S_IMODE(positions.stat().st_mode), 0o600)   # rewritten as cast writes it
        self.assertEqual(library.libraries()["px"]["server"], "px-2")
        lib = library.libraries()["px"]
        self.assertTrue(library.same_server(lib, "px-2"))
        self.assertTrue(library.same_server(lib, self.px.url))  # recorded before the id was known
        self.assertFalse(library.same_server(lib, "px-1"))

    def test_jellyfin_wrong_password_saves_nothing(self):
        rc, _, err = self.run_main("add", "jellyfin", self.jf.url, "--user", "alice", stdin="nope\n")
        self.assertEqual(rc, 1)
        self.assertIn("refused", err)
        self.assertEqual(library.libraries(), {})
        self.assertFalse(library.token_file("jellyfin").exists())

    def test_jellyfin_api_key_with_a_user(self):
        rc, _, _ = self.run_main("add", "jellyfin", self.jf.url, "--api-key", "--user", "alice", stdin=TOKEN + "\n")
        self.assertEqual(rc, 0)
        self.assertEqual(library.libraries()["jellyfin"]["user"], "u1")
        rc, _, err = self.run_main("add", "jellyfin", self.jf.url, "--api-key", "--name", "two", stdin="wrong\n")
        self.assertEqual(rc, 1)
        self.assertIn("refused", err)

    def test_removing_an_api_key_library_never_revokes_the_key(self):
        # An API key is the user's (other apps may use it): remove forgets it here only
        rc, _, _ = self.run_main("add", "jellyfin", self.jf.url, "--api-key", "--user", "alice", stdin=TOKEN + "\n")
        self.assertEqual(rc, 0)
        self.assertFalse(library.signed_in_session("jellyfin"))
        self.assertEqual(self.run_main("remove", "jellyfin")[0], 0)
        self.assertFalse(any(r[1] == "/Sessions/Logout" for r in self.jf.requests))
        self.assertEqual(library.libraries(), {})

    def test_plex_token_list_and_remove(self):
        self.add_both()
        rc, out, _ = self.run_main("list", "--json")
        self.assertEqual(json.loads(out), [
            {"name": "jf", "kind": "jellyfin", "url": self.jf.url, "signed_in": True},
            {"name": "px", "kind": "plex", "url": self.px.url, "signed_in": True}])
        rc, out, _ = self.run_main("remove", "jf")
        self.assertEqual(rc, 0)
        self.assertTrue(any(r[1] == "/Sessions/Logout" for r in self.jf.requests))  # the session ends too
        self.assertEqual(list(library.libraries()), ["px"])
        self.assertFalse(library.token_file("jf").exists())

    def test_a_read_only_config_is_refused_before_asking_and_keeps_the_token(self):
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        conf = tvcommon.config_file()
        conf.chmod(0o444)
        conf.parent.chmod(0o555)
        stdin = io.StringIO("other-token\n")
        try:
            with mock.patch.object(sys, "stdin", stdin), contextlib.redirect_stdout(io.StringIO()), \
                    contextlib.redirect_stderr(io.StringIO()) as err:
                self.assertEqual(library.main(["add", "plex", self.px.url, "--name", "px"]), 1)
        finally:
            conf.parent.chmod(0o755)
        self.assertIn("read-only", err.getvalue())
        self.assertEqual(stdin.read(), "other-token\n")  # nothing was asked
        self.assertEqual(library.read_token("px", self.px.url), TOKEN)

    def test_library_tokens_live_apart_from_the_tvs_keys(self):
        # beam forget home removes keys/home.*: a TV called home mustn't take the library's token
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "home", stdin=TOKEN + "\n")[0], 0)
        tvcommon.add_tv("home", "lg", "192.168.1.9")
        tvcommon.forget_tv("home")
        self.assertEqual(library.read_token("home", self.px.url), TOKEN)
        self.assertEqual(library.token_file("home").parent.name, "library")
        self.assertEqual(stat.S_IMODE(library.token_file("home").stat().st_mode), 0o600)

    def test_remove_forgets_it_here_before_signing_out(self):
        self.add_both()
        with mock.patch.object(tvcommon, "save_setting", side_effect=OSError("disk full")):
            rc, _, err = self.run_main("remove", "jf")
        self.assertEqual(rc, 1)
        self.assertIn("disk full", err)
        self.assertFalse(any(r[1] == "/Sessions/Logout" for r in self.jf.requests))  # the token still works
        self.assertEqual(library.read_token("jf", self.jf.url), TOKEN)  # put back: remove can run again
        self.assertEqual(self.run_main("remove", "jf")[0], 0)
        self.assertTrue(any(r[1] == "/Sessions/Logout" for r in self.jf.requests))

    def test_remove_says_when_signing_out_fails(self):
        self.add_both()
        with mock.patch.object(library.Jellyfin, "logout", side_effect=library.LibraryError("can't reach it")):
            rc, out, err = self.run_main("remove", "jf")
        self.assertEqual(rc, 0)
        self.assertIn("removed the library jf", out)
        self.assertIn("couldn't sign Beam out", err)
        self.assertIn("Dashboard > Devices", err)
        self.assertNotIn("jf", library.libraries())

    def test_remove_keeps_the_library_when_its_token_cant_go(self):
        self.add_both()
        keys = library.token_file("px").parent
        keys.chmod(0o500)
        try:
            rc, _, err = self.run_main("remove", "px")
        finally:
            keys.chmod(0o700)
        self.assertEqual(rc, 1)
        self.assertIn("couldn't remove its token", err)
        self.assertIn("px", library.libraries())  # so remove can be run again
        self.assertEqual(self.run_main("remove", "px")[0], 0)
        self.assertNotIn("px", library.libraries())
        self.assertFalse(library.token_file("px").exists())

    def test_remove_one_added_while_the_config_was_read_only(self):
        tvcommon.config_file().parent.mkdir(parents=True)
        tvcommon.config_file().write_text("")
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "px", stdin=TOKEN + "\n")[0], 0)
        self.assertIn("BEAM_LIBRARY_px", tvcommon.read_settings(tvcommon.learned_file()))
        self.assertEqual(self.run_main("remove", "px")[0], 0)  # the config is writable again
        self.assertEqual(library.libraries(), {})
        self.assertNotIn("BEAM_LIBRARY_px", tvcommon.read_settings(tvcommon.learned_file()))

    def test_bad_input_is_refused(self):
        for args in (["add", "emby", self.jf.url], ["add", "plex", "ftp://x"], ["add", "plex", "http://u:p@host"],
                     ["add", "plex", self.px.url, "--name", "Bad Name"], ["add", "plex", self.px.url, "--api-key"],
                     ["add", "plex", "http://["], ["add", "plex", "http://[::1"]):
            with self.subTest(args=args):
                self.assertEqual(self.run_main(*args, stdin=TOKEN + "\n")[0], 1)
        self.assertEqual(self.run_main("add", "plex", self.px.url, stdin="wrong\n")[0], 1)
        self.assertEqual(library.libraries(), {})

    def test_help(self):
        rc, out, _ = self.run_main("--help")
        self.assertEqual(rc, 0)
        self.assertIn("beam library search [--json] [--library NAME] [--limit N] [--] QUERY", out)


class BrowseTests(LibraryTestCase):
    def setUp(self):
        super().setUp()
        self.add_both()

    def rows(self, *args):
        rc, out, err = self.run_main(*args, "--json")
        self.assertEqual(rc, 0, err)
        return json.loads(out)

    def test_jellyfin_search_expands_a_show_and_fetches_thumbnails(self):
        rows = self.rows("search", "sev", "--library", "jf")
        self.assertEqual([r["id"] for r in rows], ["jf:m1", "jf:e1", "jf:e2", "jf:e3"])
        movie, ep = rows[0], rows[2]
        self.assertEqual({k: movie[k] for k in ("src", "type", "title", "year", "duration", "position", "subtitles")},
                         {"src": "library:jf:m1", "type": "movie", "title": "Arrival", "year": 2016, "duration": 6960,
                          "position": 600, "subtitles": True})
        self.assertEqual(movie["stream"], f"{self.jf.url}/Videos/m1/stream.mkv?static=true&mediaSourceId=srcm1")
        self.assertTrue(movie["thumb"].startswith(str(self.root / "cache" / "beam" / "thumbs")))
        self.assertEqual(pathlib.Path(movie["thumb"]).read_bytes(), JPEG)
        self.assertEqual((ep["type"], ep["show"], ep["season"], ep["episode"], ep["thumb"]), ("episode", "Severance", 1, 2, ""))
        search = [r for r in self.jf.requests if r[1].startswith("/Items?") and "searchTerm" in r[1]][0]
        self.assertIn("userId=u1", search[1])
        self.assertNotIn(TOKEN, search[1])  # the token travels in a header, not the address

    def test_thumbnails_are_cached(self):
        self.rows("recent", "--library", "jf")
        before = len(self.jf.requests)
        self.rows("recent", "--library", "jf")
        self.assertFalse(any("/Images/" in r[1] for r in self.jf.requests[before:]))

    def test_plex_search_and_recent(self):
        rows = self.rows("search", "bear", "--library", "px")
        self.assertEqual([r["id"] for r in rows], ["px:100", "px:31", "px:32"])
        self.assertEqual((rows[0]["title"], rows[0]["year"], rows[0]["duration"], rows[0]["position"]), ("Dune", 2021, 9300, 120))
        self.assertEqual(rows[0]["stream"], self.px.url + "/library/parts/77/1600000000/file.mkv")
        self.assertEqual(pathlib.Path(rows[0]["thumb"]).read_bytes(), JPEG)
        self.assertEqual((rows[2]["show"], rows[2]["season"], rows[2]["episode"]), ("The Bear", 2, 2))
        recent = self.rows("recent", "--library", "px")
        self.assertEqual([r["id"] for r in recent], ["px:31", "px:100"])  # newest first, across sections

    def test_search_takes_its_query_on_stdin(self):
        def search(*args, stdin=b""):
            out, err = io.StringIO(), io.StringIO()
            with mock.patch.object(sys, "stdin", io.TextIOWrapper(io.BytesIO(stdin))), \
                    contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                return library.main(["search", *args]), out.getvalue(), err.getvalue()
        self.px.requests.clear()
        rc, out, _ = search("--json", "--library", "px", "--stdin", stdin=b"bear\n")
        self.assertEqual(rc, 0)
        self.assertEqual([r["id"] for r in json.loads(out)], ["px:100", "px:31", "px:32"])
        asked = [urllib.parse.urlsplit(r[1]) for r in self.px.requests]
        asked = [urllib.parse.parse_qs(u.query).get("query") for u in asked if u.path == "/hubs/search"]
        self.assertEqual(asked, [["bear"]])   # the query from stdin, as Plex was asked it
        self.assertEqual(search("--stdin", "bear", stdin=b"bear\n")[0], 1)   # not both
        rc, _, err = search("--stdin", stdin=b"")
        self.assertEqual(rc, 1)
        self.assertIn("nothing came on stdin", err)

    def test_every_library_at_once_and_plain_text(self):
        rows = self.rows("recent")
        self.assertEqual({r["library"] for r in rows}, {"jf", "px"})
        rc, out, _ = self.run_main("recent")
        self.assertIn("Severance · S1E3 · Episode 3", out)
        self.assertIn("Arrival (2016)", out)

    def test_recent_is_newest_first_across_libraries(self):
        rows = self.rows("recent")
        self.assertEqual([(r["id"], r["added"]) for r in rows],
                         [("jf:m1", 120), ("px:31", 101), ("px:100", 50), ("jf:e3", 0)])

    def test_plex_search_stops_at_the_limit(self):
        rows = self.rows("search", "bear", "--library", "px", "--limit", "2")
        self.assertEqual([r["id"] for r in rows], ["px:100", "px:31"])
        leaves = [r for r in self.px.requests if r[1].startswith("/library/metadata/10/allLeaves")][-1]
        self.assertIn("X-Plex-Container-Size=2", leaves[1])

    def test_plex_shows_that_come_as_directories(self):
        rows = self.rows("search", "directory", "--library", "px")
        self.assertEqual([r["id"] for r in rows], ["px:31", "px:32"])

    def test_slow_artwork_doesnt_hold_the_rows_up(self):
        SLOW_IMAGES["seconds"] = 2
        with mock.patch.object(library, "THUMBS_WAIT", 0.3):
            start = time.monotonic()
            rows = self.rows("search", "x", "--library", "jf")
            self.assertLess(time.monotonic() - start, 1.5)
        self.assertEqual(rows[0]["id"], "jf:m1")
        self.assertEqual(rows[0]["thumb"], "")  # next time, from the cache

    def test_a_query_after_double_dash(self):
        rc, out, err = self.run_main("search", "--json", "--library", "jf", "--", "-30-", "--limit")
        self.assertEqual(rc, 0, err)
        self.assertEqual(json.loads(out)[0]["id"], "jf:m1")
        search = [r for r in self.jf.requests if "searchTerm" in r[1]][-1]
        self.assertIn("searchTerm=-30-+--limit", search[1])  # after --, every word is the query

    def test_a_library_called_library(self):
        self.assertEqual(self.run_main("add", "plex", self.px.url, "--name", "library", stdin=TOKEN + "\n")[0], 0)
        for ref in ("library:32", "library:library:32"):
            with self.subTest(ref=ref):
                lib, item = library.parse_src(ref)
                self.assertEqual((lib["name"], item), ("library", "32"))
        self.assertEqual(library.parse_src("library:jf:m1")[0]["name"], "jf")

    def test_beams_own_position_wins_over_the_servers(self):
        tvcommon.write_json(self.root / "state" / "cast" / "positions.json", {"library:jf:m1": {"pos": 1234, "dur": 6960}})
        self.assertEqual(self.rows("search", "x", "--library", "jf")[0]["position"], 1234)

    def test_a_damaged_positions_file_falls_back_to_the_server(self):
        positions = self.root / "state" / "cast" / "positions.json"
        for bad in ({"library:jf:m1": 5}, {"library:jf:m1": {"pos": "x"}}, ["library:jf:m1"]):
            with self.subTest(bad=bad):
                tvcommon.write_json(positions, bad)
                self.assertIsNone(library.local_position("library:jf:m1"))
                self.rows("search", "x", "--library", "jf")  # still lists

    def test_a_token_the_server_refuses(self):
        library.save_token("px", self.px.url, "revoked")
        rc, _, err = self.run_main("recent", "--library", "px")
        self.assertEqual(rc, 1)
        self.assertIn("refused Beam's sign-in (HTTP 401)", err)

    def test_one_library_down_still_lists_the_other(self):
        self.px.close()
        rc, out, err = self.run_main("recent", "--json")
        self.assertEqual(rc, 0)
        self.assertEqual({r["library"] for r in json.loads(out)}, {"jf"})
        self.assertIn("px: can't reach", err)

    def test_usage_errors(self):
        self.assertEqual(self.run_main("search")[0], 1)
        self.assertEqual(self.run_main("search", "x", "--library", "nope")[0], 1)
        self.assertEqual(self.run_main("explode")[0], 1)


class ErrorTests(unittest.TestCase):
    def test_redirects_keep_the_token_to_its_own_server(self):
        seen = []
        other = StubServer(lambda h: (seen.append(dict(h.headers)), reply(h, {"ok": 1})))
        same_path = []

        def redirecting(h):
            if h.path == "/away":
                h.send_response(302)
                h.send_header("Location", other.url + "/landed")
                h.send_header("Content-Length", "0")
                h.end_headers()
            elif h.path == "/here":
                h.send_response(302)
                h.send_header("Location", "/landed")
                h.send_header("Content-Length", "0")
                h.end_headers()
            else:
                same_path.append(dict(h.headers))
                reply(h, {"ok": 1})
        srv = StubServer(redirecting)
        try:
            hdrs = {"X-Plex-Token": TOKEN, "Authorization": f'MediaBrowser Token="{TOKEN}"'}
            self.assertEqual(library.request(srv.url + "/away", headers=hdrs), {"ok": 1})
            self.assertFalse(any(TOKEN in v for v in seen[0].values()), seen[0])
            self.assertEqual(library.request(srv.url + "/here", headers=hdrs), {"ok": 1})
            self.assertEqual(same_path[0]["X-Plex-Token"], TOKEN)  # the same server keeps it
        finally:
            srv.close()
            other.close()

    def test_a_redirected_head_stays_a_head(self):
        methods = []

        def redirecting(h):
            methods.append((h.command, h.path))
            if h.path == "/v":
                h.send_response(302)
                h.send_header("Location", "/w")
            else:
                h.send_response(200)
            h.send_header("Content-Length", "0")
            h.end_headers()
        srv = StubServer(redirecting)
        try:
            req = urllib.request.Request(srv.url + "/v", headers={"X-Plex-Token": TOKEN}, method="HEAD")
            with library.urlopen(req, timeout=5) as r:
                self.assertEqual(r.status, 200)
            self.assertEqual(methods, [("HEAD", "/v"), ("HEAD", "/w")])
        finally:
            srv.close()

    def test_a_cut_off_reply(self):
        def short(h):
            h.send_response(200)
            h.send_header("Content-Length", "1000")
            h.end_headers()
            h.wfile.write(b'{"partial"')
            h.close_connection = True
        srv = StubServer(short)
        try:
            with self.assertRaisesRegex(library.LibraryError, "broken reply"):
                library.request(srv.url + "/")
        finally:
            srv.close()

    def test_a_server_that_hangs_times_out(self):
        def slow(h):
            time.sleep(2)
            reply(h, {})
        srv = StubServer(slow)
        try:
            with mock.patch.object(library, "TIMEOUT", 0.3):
                t = time.monotonic()
                with self.assertRaisesRegex(library.LibraryError, r"didn't answer within 0.3s"):
                    library.request(srv.url + "/System/Info", headers={"Authorization": TOKEN})
                self.assertLess(time.monotonic() - t, 1.5)
        finally:
            srv.close()

    def test_nothing_listening(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        with self.assertRaisesRegex(library.LibraryError, f"can't reach http://127.0.0.1:{port}"):
            library.request(f"http://127.0.0.1:{port}/x?ApiKey={TOKEN}")

    def test_not_a_media_server(self):
        srv = StubServer(lambda h: reply(h, b"<html>hi</html>", ctype="text/html"))
        try:
            with self.assertRaisesRegex(library.LibraryError, "didn't answer like a media server"):
                library.request(srv.url + "/")
        finally:
            srv.close()

    def test_errors_never_carry_the_address_query(self):
        srv = StubServer(lambda h: reply(h, {}, 500))
        try:
            with self.assertRaises(library.LibraryError) as e:
                library.request(f"{srv.url}/x?X-Plex-Token={TOKEN}")
            self.assertNotIn(TOKEN, str(e.exception))
        finally:
            srv.close()

    def test_redact(self):
        self.assertEqual(library.redact(f"GET /x?a={TOKEN}&b=a%2Fb", TOKEN, "a/b"), "GET /x?a=***&b=***")


class PlayableTests(LibraryTestCase):
    """What cast gets to play an item: URLs with the token for the TV, without for ffmpeg."""

    def setUp(self):
        super().setUp()
        self.add_both()

    def test_jellyfin_direct_url_subtitles_and_probe(self):
        p = library.playable("library:jf:m1")
        self.assertEqual(p["tv_url"], f"{self.jf.url}/Videos/m1/stream.mkv?static=true&mediaSourceId=srcm1"
                                      f"&ApiKey={TOKEN}&api_key={TOKEN}")
        self.assertNotIn(TOKEN, p["url"])
        self.assertIn(TOKEN, p["headers"]["Authorization"])
        self.assertEqual((p["title"], p["duration"], p["position"], p["mime"]), ("Arrival (2016)", 6960, 600, "video/x-matroska"))
        self.assertEqual(p["subs"]["url"], f"{self.jf.url}/Videos/m1/srcm1/Subtitles/3/0/Stream.srt")  # the external one
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(pathlib.Path(library.fetch_subs(p["subs"], d)).read_bytes(), SRT)

    def test_jellyfin_pixel_format_wins_over_bit_depth(self):
        """8-bit 4:2:2 H.264 in an MP4: the pixel format the server says is the one given."""
        item = jf_movie(container="mp4")
        item["MediaSources"][0]["MediaStreams"][0]["PixelFormat"] = "yuv422p"
        with mock.patch.object(library.Jellyfin, "lookup", return_value=item):
            p = library.playable("library:jf:m1")
        self.assertEqual(p["info"]["streams"][0]["pix_fmt"], "yuv422p")

    def test_plex_direct_url_and_subtitles(self):
        p = library.playable("px:100")
        self.assertEqual(p["tv_url"], f"{self.px.url}/library/parts/77/1600000000/file.mkv?X-Plex-Token={TOKEN}")
        self.assertEqual(p["url"], f"{self.px.url}/library/parts/77/1600000000/file.mkv")
        self.assertEqual(p["headers"]["X-Plex-Token"], TOKEN)
        self.assertEqual(p["info"]["streams"][0], {"index": 0, "codec_type": "video", "codec_name": "hevc", "pix_fmt": "yuv420p10le",
                                                    "width": 1920, "height": 1080, "fps": 23.976})
        self.assertEqual((p["subs"]["url"], p["subs"]["format"]), (self.px.url + "/library/streams/5", "srt"))

    def test_a_plex_movie_in_several_files_is_refused(self):
        with self.assertRaises(library.LibraryError) as e:
            library.playable("library:px:200")
        self.assertIn("split into 2 files", str(e.exception))

    def test_an_item_the_server_doesnt_have(self):
        for src, msg in (("px:999", "px has no item 999"), ("jf:gone", "jf has no item gone")):
            with self.subTest(src=src), self.assertRaisesRegex(library.LibraryError, msg):
                library.playable(src)

    def test_item_names(self):
        self.assertEqual(library.parse_src("jf:m1")[1], "m1")
        self.assertEqual(library.parse_src("library:px:100")[1], "100")
        for bad in ("jf:../etc", "nope:1", "jf:a/b", "jf:"):
            with self.subTest(bad=bad), self.assertRaises(library.LibraryError):
                library.parse_src(bad)
        with self.assertRaisesRegex(library.LibraryError, "which library"):
            library.parse_src("m1")  # two libraries: the name is needed

    def test_describe_and_a_season_from_an_episode(self):
        self.assertEqual(library.describe(["jf:m1"]), [("library:jf:m1", "Arrival (2016)")])
        self.assertEqual(library.describe(["jf:e2"], folder=True),
                         [("library:jf:e2", "Severance · S1E2 · Episode 2"), ("library:jf:e3", "Severance · S1E3 · Episode 3")])
        self.assertEqual([s for s, _ in library.describe(["px:32"], folder=True)], ["library:px:32", "library:px:33"])
        self.assertEqual(len(library.describe(["px:100"], folder=True)), 1)  # a movie is just itself


class CorpusTests(unittest.TestCase):
    """What cast asks of a library, as a table (tests/library_corpus.json) that the Go port
    (#103) is held to as well."""

    maxDiff = None

    @classmethod
    def setUpClass(cls):
        cls.corpus = json.loads((ROOT / "tests" / "library_corpus.json").read_text(encoding="utf-8"))

    def test_playing_an_item(self):
        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(os.environ, {"XDG_STATE_HOME": tmp}):
            for case in self.corpus["items"]:
                with self.subTest(server=case["server"], item=case["name"]):
                    srv = library.SERVERS[case["server"]](
                        {"name": "films", "kind": case["server"], "url": self.corpus["url"], "user": "u1"},
                        token=self.corpus["token"])
                    srv.lookup = lambda item_id, item=case["item"]: item
                    self.assertEqual(library.label(srv.row(case["item"])), case["label"])
                    if "error" in case:
                        with self.assertRaises(library.LibraryError) as e:
                            srv.playable("x")
                        self.assertEqual((str(e.exception), e.exception.log_message), (case["error"], case["log"]))
                        continue
                    got = json.dumps(srv.playable("x")).replace(library.device_id(), "DEVICE")
                    self.assertEqual(json.loads(got), case["playable"])

    def test_where_a_token_may_go(self):
        for case in self.corpus["same_origin"]:
            with self.subTest(case=case):
                self.assertIs(library.same_origin(case["from"], case["to"]), case["same"])
        for case in self.corpus["without_secret_params"]:
            with self.subTest(case=case):
                self.assertEqual(library.without_secret_params(case["in"]), case["out"])

    def test_the_same_server(self):
        for case in self.corpus["same_server"]:
            with self.subTest(case=case):
                self.assertEqual(library.identity(case), case["identity"])
                self.assertIs(library.same_server(case, case["recorded"]), case["same"])


class BeamLibraryShellTests(unittest.TestCase):
    """beam library ... reaches library.py, and beam cast --library reaches cast play."""

    def test_dispatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            fake = root / "bin"
            fake.mkdir()
            log = root / "calls"
            (fake / "cast").write_text(f'#!/bin/sh\necho "cast $*" >>"{log}"\n')
            (fake / "cast").chmod(0o755)
            env = {**os.environ, "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                   "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
            env.pop("BEAM_TV", None)
            run = lambda *a: subprocess.run([str(BIN / "beam"), *a], capture_output=True, text=True,  # noqa: E731
                                            env=env, timeout=60, check=False)
            r = run("library", "list", "--json")
            self.assertEqual((r.returncode, r.stdout.strip()), (0, "[]"), r.stderr)
            r = run("library", "search", "x")
            self.assertEqual(r.returncode, 1)
            self.assertIn("no library set up", r.stderr)
            r = run("cast", "--library", "jf:m1")
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(log.read_text().strip(), "cast play --library jf:m1")


if __name__ == "__main__":
    unittest.main()
