"""The dlna command's contract: what beam and the people who type it see.

Each test runs `dlna` as a subprocess in a scratch home against the stub renderer on a
loopback address of its own (dlna_stub.py) and checks stdout and stderr byte for byte, the exit code and
what the stub received. The command is beam-core's alone, so it runs with BEAM_IMPL=go only.
"""
import errno
import os
import pty
import select
import signal
import socket
import subprocess
import sys
import threading
import time
import unittest
import http.client
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import dlna_stub  # noqa: E402
import harness  # noqa: E402
from dlna_stub import AVT, RC  # noqa: E402

TV = None          # the stub's address (127.x.y.z, or 127.0.0.1 off Linux), set as it starts
ME = "127.0.0.1"   # this computer's, as the TV sees it: where dlna serves the video
USAGE = b"""dlna \xe2\x80\x94 talk to any DLNA/UPnP TV (LG, Samsung, ...).

  dlna cast <host> <file> [subs.srt]
                               serve a local video file and play it on the TV; Ctrl-C stops.
                               A subtitle file next to the video (same name, .srt) is found
                               on its own. Prints "position <secs> <total>" while it plays
                               and exits when the TV stops playing it.
  dlna seek <host> <secs|H:MM:SS>  jump to a point in what the TV is playing
  dlna state <host>            the TV's player state (PLAYING, STOPPED, ...); fails if it doesn't answer
  dlna volume <host> [N]       show or set the volume (RenderingControl)
  dlna mute <host> on|off

The TV fetches the file from this machine on TCP port $DLNA_PORT (default 8765) and
answers discovery on UDP to the same port, so a firewall must allow both:
  sudo ufw allow from <tv-ip> to any port 8765      (or just: beam firewall)
"""
FLAGS = "DLNA.ORG_OP=01;DLNA.ORG_FLAGS=01700000000000000000000000000000"


def envelope(service, action, args):
    body = "".join(f"<{k}>{v}</{k}>" for k, v in args)
    return ('<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
            's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>'
            f'<u:{action} xmlns:u="{service}">{body}</u:{action}></s:Body></s:Envelope>')


def esc(s):
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def didl(title, url, mime, subs_url=None):
    raw = title.encode()
    if len(raw) > 110:
        title = raw[:107].decode("utf-8", errors="ignore").rstrip() + "…"
    subs = (f'<res protocolInfo="http-get:*:text/srt:*">{esc(subs_url)}</res>'
            f'<sec:CaptionInfoEx sec:type="srt">{esc(subs_url)}</sec:CaptionInfoEx>') if subs_url else ""
    return ('<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" '
            'xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" '
            'xmlns:sec="http://www.sec.co.kr/">'
            f'<item id="0" parentID="-1" restricted="1"><dc:title>{esc(title)}</dc:title>'
            '<upnp:class>object.item.videoItem</upnp:class>'
            f'<res protocolInfo="http-get:*:{mime}:*">{esc(url)}</res>{subs}</item></DIDL-Lite>')


def reap(p):
    """Stop and reap a child a failed test left running (a listener, or a client polling the stub)."""
    if p.poll() is None:
        p.terminate()
        try:
            p.wait(timeout=5)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
    for f in (p.stdout, p.stderr):
        if f and not f.closed:
            f.close()


class Output:
    """Collects a running process's stdout (a pipe or a pty) as it comes."""

    def __init__(self, fd):
        self.fd, self.data, self.lock = fd, b"", threading.Lock()
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        while True:
            try:
                chunk = os.read(self.fd, 4096)
            except OSError:   # a pty's reader gets EIO once the other end is closed
                return
            if not chunk:
                return
            with self.lock:
                self.data += chunk

    def text(self):
        with self.lock:
            return self.data

    def wait_for(self, needle, timeout=40):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if needle in self.text():
                return
            time.sleep(0.05)
        raise AssertionError(f"timed out waiting for {needle!r}; got {self.text()!r}")


@unittest.skipUnless(harness.IMPL == "go", "dlna is beam-core's alone (BEAM_IMPL=go)")
class DlnaContract(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        global TV
        try:
            cls.tv = dlna_stub.Renderer()
        except dlna_stub.NoSSDPPort as e:
            if os.environ.get("BEAM_CONTRACT_STRICT"):   # CI: a skip mustn't pass for a pass
                raise
            raise unittest.SkipTest(str(e)) from None
        TV = cls.tv.host
        cls.home = harness.Home()

    @classmethod
    def tearDownClass(cls):
        cls.tv.close()
        cls.home.cleanup()

    def setUp(self):
        self.tv.reset()
        self.port = harness.free_port()
        self.env = {"DLNA_PORT": str(self.port)}
        self.home.config.write_text("")

    def dlna(self, *args, env=None, timeout=60):
        return self.home.run("dlna", *args, env={**self.env, **(env or {})}, timeout=timeout)

    def assertRan(self, p, stdout=b"", stderr=b"", code=0):
        self.assertEqual((p.stdout, p.stderr, p.returncode), (stdout, stderr, code))

    def ctrl(self, service):
        return self.tv.base + ("/ctl/avt" if service == AVT else "/ctl/rc")

    def assertSent(self, action, service, args, index=-1):
        calls = self.tv.calls(action)
        self.assertTrue(calls, f"{action} wasn't sent; got {self.tv.names()}")
        call = calls[index]
        self.assertEqual(call["body"], envelope(service, action, args))
        self.assertEqual(call["soapaction"], f'"{service}#{action}"')
        self.assertEqual(call["content_type"], 'text/xml; charset="utf-8"')
        self.assertEqual(call["path"], "/ctl/avt" if service == AVT else "/ctl/rc")

    # ----- usage -----

    def test_help_and_usage(self):
        for args in (["--help"], ["-h"], ["--help", "x"]):
            self.assertRan(self.dlna(*args), USAGE)
        for args in ([], ["nope"], ["state"], ["state", TV, "x"], ["cast", TV], ["seek", TV],
                     ["volume", TV, "-5"], ["volume", TV, "x"], ["volume", TV, "1", "2"],
                     ["mute", TV, "maybe"], ["mute", TV]):
            with self.subTest(args=args):
                self.assertRan(self.dlna(*args), USAGE, code=2)
        self.assertEqual(self.tv.searches, [])

    # ----- discovery -----

    def test_state_discovers_by_unicast_ssdp_from_dlna_port(self):
        self.tv.state = "NO_MEDIA_PRESENT"
        self.assertRan(self.dlna("state", TV), b"NO_MEDIA_PRESENT\n")
        (data, src), = self.tv.searches
        self.assertEqual(data, (b'M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: "ssdp:discover"\r\n'
                                b'MX: 2\r\nST: urn:schemas-upnp-org:service:AVTransport:1\r\n\r\n'))
        self.assertEqual(src, (ME, self.port))   # the reply comes back to the port the firewall opens
        self.assertEqual(self.tv.desc_gets, 1)
        self.assertSent("GetTransportInfo", AVT, [("InstanceID", 0)])

    def test_dlna_port_comes_from_the_config_and_the_environment_wins(self):
        other = harness.free_port()
        self.home.config.write_text('# casting\nexport DLNA_PORT="${PORT_FROM_ENV}"  # comment\n')
        self.assertRan(self.dlna("state", TV, env={"DLNA_PORT": "", "PORT_FROM_ENV": str(other)}), b"STOPPED\n")
        self.assertEqual(self.tv.searches[-1][1][1], other)
        self.assertRan(self.dlna("state", TV), b"STOPPED\n")   # DLNA_PORT in the environment
        self.assertEqual(self.tv.searches[-1][1][1], self.port)

    def test_dlna_port_from_the_learned_file_when_the_config_has_none(self):
        learned = self.home.root / "state" / "beam" / "learned"
        learned.parent.mkdir(parents=True, exist_ok=True)
        other = harness.free_port()
        learned.write_text(f"DLNA_PORT={other}\n")
        try:
            self.assertRan(self.dlna("state", TV, env={"DLNA_PORT": ""}), b"STOPPED\n")
            self.assertEqual(self.tv.searches[-1][1][1], other)
        finally:
            learned.unlink()

    def test_no_answer(self):
        self.tv.ssdp_reply = None
        start = time.monotonic()
        self.assertRan(self.dlna("volume", TV), code=1, stderr=(
            f"dlna: {TV} didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n"
            "probably dropping the reply. Fix it once with:  beam firewall\n").encode())
        self.assertGreaterEqual(time.monotonic() - start, 2.9)

    def test_reply_without_a_location(self):
        self.tv.ssdp_reply = "HTTP/1.1 200 OK\r\nST: upnp:rootdevice\r\n\r\n"
        self.assertRan(self.dlna("state", TV), stderr=b"dlna: DLNA reply had no description URL\n", code=1)

    def test_location_header_any_case_and_spacing(self):
        self.tv.ssdp_reply = f"HTTP/1.1 200 OK\r\nExt:\r\nlocation:    {self.tv.base}/desc.xml\r\n\r\n"
        self.assertRan(self.dlna("state", TV), b"STOPPED\n")

    def test_description_must_be_on_the_tv(self):
        for loc in ("http://192.0.2.99/d.xml", "file:///etc/passwd", f"ftp://{TV}/d.xml"):
            with self.subTest(loc=loc):
                self.tv.ssdp_reply = f"HTTP/1.1 200 OK\r\nLOCATION: {loc}\r\n\r\n"
                self.assertRan(self.dlna("state", TV),
                               stderr=f"dlna: the TV's description URL isn't on {TV}: {loc}\n".encode(), code=1)
        self.assertEqual(self.tv.desc_gets, 0)

    def test_description_errors(self):
        self.tv.desc_status = 404
        self.assertRan(self.dlna("state", TV), code=1, stderr=(
            f"dlna: couldn't read the TV's description at {self.tv.base}/desc.xml (HTTP Error 404: Not Found)\n"
            .encode()))
        self.tv.desc_status, self.tv.desc_headers = 302, {"Location": "http://192.0.2.99/elsewhere.xml"}
        self.assertRan(self.dlna("state", TV), code=1, stderr=(
            f"dlna: couldn't read the TV's description at {self.tv.base}/desc.xml (HTTP Error 302: Found)\n"
            .encode()))
        self.assertEqual(self.tv.desc_gets, 2)   # the redirect isn't followed

    def test_service_missing(self):
        self.tv.desc = dlna_stub.description([(AVT, "/ctl/avt")])
        self.assertRan(self.dlna("volume", TV), stderr=b"dlna: the TV doesn't offer RenderingControl\n", code=1)
        self.tv.desc = dlna_stub.description([(RC, "/ctl/rc")])
        self.assertRan(self.dlna("state", TV), stderr=b"dlna: the TV doesn't offer AVTransport\n", code=1)

    def test_control_url_must_be_on_the_tv(self):
        self.tv.desc = dlna_stub.description([(AVT, "http://192.0.2.99/ctl")])
        self.assertRan(self.dlna("state", TV), code=1,
                       stderr=f"dlna: the TV's control URL isn't on {TV}: http://192.0.2.99/ctl\n".encode())

    def test_control_urls_resolve_against_the_description(self):
        self.tv.desc = dlna_stub.description([(RC, "ctl/rc"), (AVT, f"  {self.tv.base}/ctl/avt  ")])
        self.assertRan(self.dlna("volume", TV), b"21\n")
        self.assertRan(self.dlna("state", TV), b"STOPPED\n")

    def test_control_url_refused(self):
        with socket.socket() as s:
            s.bind((TV, 0))
            closed = s.getsockname()[1]
        self.tv.desc = dlna_stub.description([(AVT, f"http://{TV}:{closed}/a"),
                                              (RC, f"http://{TV}:{closed}/r")])
        self.assertRan(self.dlna("state", TV), b"?\n")   # state is soft: unknown, not an error
        refused = f"<urlopen error [Errno {errno.ECONNREFUSED}] {os.strerror(errno.ECONNREFUSED)}>"
        self.assertRan(self.dlna("volume", TV), code=1,
                       stderr=f"dlna: TV didn't answer GetVolume: {refused}\n".encode())

    # ----- state, volume, mute, seek -----

    def test_state(self):
        self.assertRan(self.dlna("state", TV), b"STOPPED\n")
        self.tv.fail["GetTransportInfo"] = (500, "<s:Fault/>")
        self.assertRan(self.dlna("state", TV), b"?\n")
        self.tv.fail["GetTransportInfo"] = (200, "<CurrentTransportState>NOT VALID</CurrentTransportState>")
        self.assertRan(self.dlna("state", TV), b"?\n")

    def test_volume(self):
        self.assertRan(self.dlna("volume", TV), b"21\n")
        self.assertSent("GetVolume", RC, [("InstanceID", 0), ("Channel", "Master")])
        for given, sent in (("37", 37), ("150", 100), ("007", 7), ("0", 0), ("٥٠", 50)):
            with self.subTest(given=given):
                self.assertRan(self.dlna("volume", TV, given))
                self.assertSent("SetVolume", RC, [("InstanceID", 0), ("Channel", "Master"), ("DesiredVolume", sent)])

    def test_volume_unknown_and_rejected(self):
        self.tv.fail["GetVolume"] = (200, "<CurrentVolume>loud</CurrentVolume>")
        self.assertRan(self.dlna("volume", TV), b"?\n")
        fault = "<s:Fault>" + "x" * 400 + "</s:Fault>"
        self.tv.fail["GetVolume"] = (500, fault)
        self.assertRan(self.dlna("volume", TV), code=1,
                       stderr=f"dlna: TV rejected GetVolume: {fault[:300]}\n".encode())
        self.tv.fail["SetVolume"] = (401, "nope")
        self.assertRan(self.dlna("volume", TV, "3"), code=1, stderr=b"dlna: TV rejected SetVolume: nope\n")

    def test_a_redirect_from_the_tv_isnt_followed(self):
        # The TV's control URL answers a SOAP action with a redirect: dlna doesn't go there
        # (with a GET, where the TV itself couldn't reach); the 3xx is the TV rejecting it
        for code in (301, 302, 303, 307, 308):
            with self.subTest(code=code):
                self.tv.fail["GetVolume"] = (code, "moved", {"Location": f"{self.tv.base}/elsewhere"})
                self.assertRan(self.dlna("volume", TV), code=1, stderr=b"dlna: TV rejected GetVolume: moved\n")
                self.tv.fail["GetTransportInfo"] = (code, "moved", {"Location": f"{self.tv.base}/elsewhere"})
                self.assertRan(self.dlna("state", TV), b"?\n")   # state is soft
        # even when the Location doesn't parse
        for loc in ("http://a b/x", "%zz"):
            with self.subTest(loc=loc):
                self.tv.fail["GetVolume"] = (302, "moved", {"Location": loc})
                self.assertRan(self.dlna("volume", TV), code=1, stderr=b"dlna: TV rejected GetVolume: moved\n")
        self.assertEqual(self.tv.other_gets, [])

    def test_a_reply_is_read_up_to_256_kb(self):
        # a reply that never ends can't fill the memory: what's past 256 KiB isn't read
        tag = "<CurrentVolume>42</CurrentVolume>"
        self.tv.fail["GetVolume"] = (200, " " * (256 * 1024 - len(tag)) + tag)
        self.assertRan(self.dlna("volume", TV), b"42\n")
        self.tv.fail["GetVolume"] = (200, " " * (256 * 1024 - len(tag) + 1) + tag)
        self.assertRan(self.dlna("volume", TV), b"?\n")

    def test_mute(self):
        self.assertRan(self.dlna("mute", TV, "on"))
        self.assertSent("SetMute", RC, [("InstanceID", 0), ("Channel", "Master"), ("DesiredMute", 1)])
        self.assertRan(self.dlna("mute", TV, "off"))
        self.assertSent("SetMute", RC, [("InstanceID", 0), ("Channel", "Master"), ("DesiredMute", 0)])

    def test_seek(self):
        for given, target in (("90", "0:01:30"), ("1:02:03", "1:02:03"), ("12.7", "0:00:12"),
                              (" 0:00:05 ", "0:00:05"), ("100:00:00", "100:00:00"), ("3725.0", "1:02:05")):
            with self.subTest(given=given):
                self.assertRan(self.dlna("seek", TV, given))
                self.assertSent("Seek", AVT, [("InstanceID", 0), ("Unit", "REL_TIME"), ("Target", target)])

    def test_seek_refuses_what_isnt_a_time(self):
        for given, shown in (("abc", "'abc'"), ("it's", '"it\'s"'), ("1:2:3", "'1:2:3'"), ("", "''"),
                             ("-5", "'-5'"), ("1:00", "'1:00'")):
            with self.subTest(given=given):
                self.assertRan(self.dlna("seek", TV, given), code=1,
                               stderr=f"dlna: can't read {shown} as a time; use seconds or H:MM:SS\n".encode())
        self.assertEqual(self.tv.searches, [])

    # ----- cast -----

    def video(self, name, data=b"0123456789abcdef"):
        path = self.home.root / "videos" / name
        path.parent.mkdir(exist_ok=True)
        path.write_bytes(data)
        return path

    def test_cast_refuses_missing_files(self):
        self.assertRan(self.dlna("cast", TV, "nothing.mp4"), stderr=b"dlna: no such file: nothing.mp4\n", code=1)
        vid = self.video("a.mp4")
        self.assertRan(self.dlna("cast", TV, vid, "none.srt"), stderr=b"dlna: no such subtitle file: none.srt\n",
                       code=1)
        self.assertEqual(self.tv.searches, [])

    def test_cast_plays_follows_and_finishes(self):
        vid = self.video("a b.beamtest")
        self.tv.script = [("PLAYING", "0:00:03", "0:00:40"), ("PAUSED_PLAYBACK", "0:00:05", "0:00:40"),
                          ("TRANSITIONING", "NOT_IMPLEMENTED", "0:00:40"), ("PLAYING", "7", "0:00:00")]
        p = self.dlna("cast", TV, vid, timeout=90)
        self.assertRan(p, b"casting a b.beamtest. Ctrl-C to stop.\nplaying on the TV.\n"
                          b"position 3 40 PLAYING\nposition 5 40 PAUSED_PLAYBACK\nposition 7 0 PLAYING\nfinished.\n")
        url = f"http://{ME}:{self.port}/a%20b.beamtest"
        names = self.tv.names()
        self.assertEqual(names[:2], ["Stop", "SetAVTransportURI"])
        self.assertSent("Stop", AVT, [("InstanceID", 0)], index=0)
        self.assertSent("SetAVTransportURI", AVT, [("InstanceID", 0), ("CurrentURI", esc(url)),
                                                   ("CurrentURIMetaData", esc(didl("a b.beamtest", url, "video/mp4")))])
        self.assertSent("Play", AVT, [("InstanceID", 0), ("Speed", 1)])
        # the stub notes its fetch once it has read it all, in a thread of its own: wait for that
        self.tv.wait_for(lambda: self.tv.fetches, timeout=10, what="the TV's fetch of the video")
        self.assertEqual(self.tv.fetches, [206])
        self.assertNotIn("Stop", names[2:])

    def test_cast_on_a_terminal(self):
        vid = self.video("t.mp4")
        self.tv.script = [("PLAYING", "0:00:03", "0:00:40"), ("PAUSED_PLAYBACK", "1:00:05", "")]
        master, slave = pty.openpty()
        try:
            p = self.home.popen("dlna", "cast", TV, vid, env=self.env, stdout=slave, stderr=subprocess.PIPE)
            self.addCleanup(reap, p)
            os.close(slave)
            out = Output(master)
            p.wait(timeout=90)
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline and select.select([master], [], [], 0.1)[0]:
                time.sleep(0.1)
            time.sleep(0.2)
            self.assertEqual((out.text(), p.stderr.read(), p.returncode), (
                b"casting t.mp4. Ctrl-C to stop.\r\nplaying on the TV.\r\n"
                b"\r0:00:03 / 0:00:40  playing  \r1:00:05 / ?  paused  \r\nfinished.\r\n", b"", 0))
            p.stderr.close()
        finally:
            os.close(master)

    def start_cast(self, *args):
        p = self.home.popen("dlna", "cast", TV, *args, env=self.env, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(reap, p)
        out = Output(p.stdout.fileno())
        try:
            out.wait_for(b"playing on the TV.\n")
        except AssertionError:
            p.kill()
            p.wait()
            raise
        return p, out

    def stop_cast(self, p, out, sig):
        p.send_signal(sig)
        p.wait(timeout=30)
        time.sleep(0.2)
        err = p.stderr.read()
        p.stdout.close()
        p.stderr.close()
        return out.text(), err, p.returncode

    def test_ctrl_c_stops_the_tv(self):
        vid = self.video("c.mp4")
        self.tv.script, self.tv.stop_at_end = [("PLAYING", "0:00:01", "0:00:40")], False
        p, out = self.start_cast(vid)
        out.wait_for(b"position 1 40 PLAYING\n")  # printed, not only asked for
        text, err, code = self.stop_cast(p, out, signal.SIGINT)
        self.assertRegex(text, rb"\Acasting c\.mp4\. Ctrl-C to stop\.\nplaying on the TV\.\n"
                               rb"(position 1 40 PLAYING\n)+\nstopped\.\n\Z")
        self.assertEqual((err, code), (b"", 0))
        self.assertEqual(self.tv.names()[-1], "Stop")
        self.assertSent("Stop", AVT, [("InstanceID", 0)])

    def test_an_ignored_ctrl_c(self):
        # as a script's `dlna cast film.mkv &` ignores the Ctrl-C for what's in front
        vid = self.video("i.mp4")
        self.tv.script = [("PLAYING", "0:00:01", "0:00:40")] * 3
        p = harness.ignoring(self, "INT", [*self.home.argv("dlna"), "cast", TV, vid], {**self.home.env, **self.env},
                             self.home.root, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(reap, p)
        out = Output(p.stdout.fileno())
        out.wait_for(b"position 1 40 PLAYING\n")
        harness.outlives(self, p, signal.SIGINT)
        self.assertEqual(p.wait(timeout=60), 0)
        self.assertTrue(out.text().endswith(b"finished.\n"), out.text())

    def test_sigterm_stops_too_and_the_server_serves_ranges_and_subtitles(self):
        name = "é" * 60 + " & <x>.mp4"
        vid = self.video(name)
        srt = vid.with_name(vid.name[:-4] + ".srt")
        srt.write_bytes(b"1\n00:00:01,000 --> 00:00:02,000\nHello\n")
        vid.with_name(vid.name[:-4] + ".en.srt").write_bytes(b"not this one")
        self.tv.script, self.tv.stop_at_end = [("PLAYING", "0:00:01", "0:00:40")], False
        p, out = self.start_cast(vid)
        try:
            base = f"http://{ME}:{self.port}"
            url = f"{base}/{urllib.parse.quote(name)}"
            subs_url = f"{base}/subtitles.srt"
            self.assertSent("SetAVTransportURI", AVT, [("InstanceID", 0), ("CurrentURI", esc(url)),
                                                       ("CurrentURIMetaData", esc(didl(name, url, "video/mp4",
                                                                                       subs_url)))])
            self.check_server(urllib.parse.urlsplit(url).path)
        finally:
            text, err, code = self.stop_cast(p, out, signal.SIGTERM)
        self.assertTrue(text.startswith(f"casting {name} with subtitles {srt.name}. Ctrl-C to stop.\n"
                                        "playing on the TV.\n".encode()), text)
        self.assertTrue(text.endswith(b"\nstopped.\n"), text)
        self.assertEqual((err, code), (b"", 0))

    def check_server(self, path):
        def get(method, target, **headers):
            conn = http.client.HTTPConnection(ME, self.port, timeout=10)
            conn.request(method, target, headers=headers)
            r = conn.getresponse()
            body = r.read()
            conn.close()
            return r.status, {k: v for k, v in r.getheaders() if k not in ("Date", "Server", "Connection")}, body

        payload = b"0123456789abcdef"
        subs_url = f"http://{ME}:{self.port}/subtitles.srt"

        def video_headers(length, extra=()):
            return {**dict(extra), "Content-Type": "video/mp4", "Accept-Ranges": "bytes", "Content-Length": str(length),
                    "transferMode.dlna.org": "Streaming", "contentFeatures.dlna.org": FLAGS,
                    "CaptionInfo.sec": subs_url}

        self.assertEqual(get("GET", path), (200, video_headers(16), payload))
        self.assertEqual(get("GET", "/anything", Range="bytes=4-9"),
                         (206, video_headers(6, [("Content-Range", "bytes 4-9/16")]), payload[4:10]))
        self.assertEqual(get("GET", path, Range="bytes=-5"),
                         (206, video_headers(5, [("Content-Range", "bytes 11-15/16")]), payload[11:]))
        self.assertEqual(get("GET", path, Range="bytes=10-99"),
                         (206, video_headers(6, [("Content-Range", "bytes 10-15/16")]), payload[10:]))
        self.assertEqual(get("GET", path, Range="bytes=0-1,4-5"),
                         (206, video_headers(2, [("Content-Range", "bytes 0-1/16")]), payload[:2]))
        self.assertEqual(get("GET", path, Range="pages=1-2"), (200, video_headers(16), payload))
        # a header is ISO-8859-1 to Python's http.server: a UTF-8 digit's bytes aren't a digit
        self.assertEqual(get("GET", path, Range="bytes=\u0663-".encode()), (200, video_headers(16), payload))
        self.assertEqual(get("HEAD", path, Range="bytes=2-3"),
                         (206, video_headers(2, [("Content-Range", "bytes 2-3/16")]), b""))
        for bad in ("bytes=50-60", "bytes=9-3", "bytes=-0"):
            with self.subTest(range=bad):
                self.assertEqual(get("GET", path, Range=bad)[0], 416)
        srt = b"1\n00:00:01,000 --> 00:00:02,000\nHello\n"
        srt_headers = {"Content-Type": "text/srt", "Content-Length": str(len(srt))}
        self.assertEqual(get("GET", "/subtitles.srt", Range="bytes=0-1"), (200, srt_headers, srt))
        self.assertEqual(get("HEAD", "/x.srt"), (200, srt_headers, b""))
        self.assertEqual(get("POST", path)[0], 501)
