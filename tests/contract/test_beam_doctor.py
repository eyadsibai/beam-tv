"""Contract tests for `beam doctor` (Go core phase 8, B1): its checks and fixes, as text and as
--json, its exit code, and that it only looks. See beam_harness.py for what runs.

Every address here is this computer's own (or TEST-NET's, where nothing may be asked), and
LG's server for Developer Mode is a stand-in on 127.0.0.1. What needs a file of root's or a
device (ufw's rules, a USB adapter) is in core/internal/doctor's own tests.
"""
import contextlib
import http.server
import json
import os
import pathlib
import re
import socket
import sys
import threading
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from beam_harness import BeamTestCase, GO  # noqa: E402

os.environ["BEAM_NO_DISCOVERY"] = "1"
LINUX = sys.platform.startswith("linux")
HERE = "127.0.0.9" if LINUX else "127.0.0.1"   # this computer, where nothing has a TV's port


def setUpModule():
    """On a Mac, HERE is the address the simulators other tests in this run share are on, and
    they stay up till the end: they go now, and the next test that needs one starts it again."""
    if LINUX:
        return
    for name in ("cast_harness", "lg_harness", "androidtv_harness", "samsung_harness"):
        m = sys.modules.get(name)
        if m is not None and getattr(m, "_sim", None) is not None:
            m._sim.stop()
            m._sim = None
    m = sys.modules.get("speaker_harness")
    for sim in getattr(m, "_sims", {}).values():
        sim.stop()
    if m is not None:
        m._sims.clear()
OK, WARN, FAIL, SKIP = "ok", "warn", "fail", "skip"
PYTHON = f"python {sys.version_info[0]}.{sys.version_info[1]}"


@contextlib.contextmanager
def answering(host=HERE):
    """A port that takes connections, and says nothing."""
    with socket.create_server((host, 0)) as s:
        yield s.getsockname()[1]


@contextlib.contextmanager
def silent(host=HERE):
    """A port that never answers, as a TV that's off doesn't: its queue is full (Linux)."""
    with socket.socket() as s:
        s.bind((host, 0))
        s.listen(0)
        full = []
        for _ in range(4):
            c = socket.socket()
            c.setblocking(False)
            c.connect_ex(s.getsockname())
            full.append(c)
        time.sleep(0.2)
        try:
            yield s.getsockname()[1]
        finally:
            for c in full:
                c.close()


class LGServer(http.server.BaseHTTPRequestHandler):
    """LG's Developer Mode server: says `reply`, after `wait` seconds."""
    reply, asked = {}, []

    def do_GET(self):
        type(self).asked.append(self.path)
        body = json.dumps(self.reply).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class DoctorCase(BeamTestCase):
    part = "doctor"
    core = True   # it looks at the beam-core beside beam

    def setUp(self):
        super().setUp()
        for tool in ("ffmpeg", "yt-dlp"):
            self.home.stub(tool, "exit 99")
        self.home.keys.mkdir(mode=0o700)

    def key(self, name, mode=0o600, text="k\n"):
        f = self.home.keys / name
        f.write_text(text)
        f.chmod(mode)

    def scene(self, name):
        d = self.home.config.parent / "scenes"
        d.mkdir(exist_ok=True)
        (d / name).write_text("tv on\n")
        return d / name

    def unit(self, name, text):
        f = self.home.root / "config" / "systemd" / "user" / name
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)
        return f

    def doctor(self, *before, **kw):
        """beam [before] doctor --json: {(group, title): check}, and that ok and the exit code agree."""
        p = self.home.beam(*before, "doctor", "--json", **kw)
        self.assertEqual(p.stderr.decode(), "")
        data = json.loads(p.stdout)
        self.assertEqual(list(data), ["ok", "checks"])
        for c in data["checks"]:
            self.assertEqual(list(c), ["group", "status", "title", "detail", "fix"])
        self.assertEqual(data["ok"], all(c["status"] != FAIL for c in data["checks"]))
        self.assertEqual(p.returncode, 0 if data["ok"] else 1)
        if GO:
            self.no_bash_ran("beam doctor")
        return {(c["group"], c["title"]): c for c in data["checks"]}

    def said(self, checks, group, title, status, detail="", fix=""):
        c = checks.get((group, title))
        self.assertIsNotNone(c, f"no {group} / {title} in {sorted(checks)}")
        self.assertEqual((c["status"], c["detail"], c["fix"]), (status, detail, fix))


class Text(DoctorCase):
    def test_all_of_it(self):
        with answering() as tv, answering() as den:
            self.write(f'BEAM_TV=bedroom\nBEAM_TV_bedroom="androidtv {HERE} api_port={tv} mac=aa:bb:cc:dd:ee:ff speaker=den"\n'
                       f'BEAM_TV_box="dlna {HERE}"\nBEAM_SPEAKER_den="heos {HERE} port={den}"\n')
            self.key("androidtv-cert.pem")
            self.key("androidtv-key.pem")
            last = [f"  ✓ log: {self.home.log}  (beam logs; beam logs --bundle for a bug report)", "all good", ""]
            casting = ["casting:", "  ✓ cast service: not running; it starts with the next cast"]
            screen = ["screen:", "  - wireless screen: needs Linux"]
            if LINUX:
                casting.append("  ✓ firewall: ufw isn't running, so nothing is blocked")
                screen = ["screen:", "  - wireless screen: Sunshine isn't installed (only needed for beam screen)"]
            self.ok("doctor", out="\n".join([
                "config:", "  ✓ config: 2 TVs, 1 speaker", "  ✓ commands go to: bedroom",
                "tools:", f"  ✓ {PYTHON}", "  ✓ jq", "  ✓ ffmpeg", "  ✓ yt-dlp", "  ✓ beam-core",
                "tv bedroom:", "  ✓ paired", f"  ✓ answers: {HERE}",
                "tv box:", f"  - answers: {HERE}: a casting-only TV is checked when you cast",
                "speaker den:", f"  ✓ answers: {HERE} (heos)", *casting, *screen, "log:", *last]))

    def test_what_to_fix(self):
        p = self.home.beam("doctor")
        self.assertEqual((p.returncode, p.stderr), (1, b""))
        out = p.stdout.decode()
        self.assertTrue(out.startswith(f"config:\n  ✗ a TV: no TV set up in {self.home.config}  → beam setup\ntools:\n"), out)
        self.assertTrue(out.endswith("\n1 to fix\n"), out)
        self.assertNotIn("casting:", out)
        self.assertNotIn("screen:", out)

    def test_usage(self):
        for args in (["--bogus"], ["now"], ["--json", "--json"]):
            with self.subTest(args=args):
                self.fails("doctor", *args, code=2, err="usage: beam doctor [--json]\n")

    def test_its_line_in_the_log(self):
        self.home.beam("doctor")
        self.assertRegex(self.home.log.read_text().splitlines()[-1], r"^\S+ beam (ERROR|INFO|WARN) \[\d+\] doctor: exit 1 in \d")


class Config(DoctorCase):
    def test_the_tv_commands_go_to(self):
        self.write(f'BEAM_TV=kitchen\nBEAM_TV_living="dlna {HERE}"\nBEAM_TV_bed="dlna {HERE}"\n')
        gone = "no TV called 'kitchen' (known: living, bed)"
        self.said(self.doctor(), "config", "commands go to", FAIL, gone, "beam use <tv>   (see: beam tvs)")
        for args, env in (([], {"BEAM_TV": "kitchen"}), (["-t", "kitchen"], {})):
            self.said(self.doctor(*args, env=env), "config", "commands go to", FAIL, gone,
                      "beam use <tv>   (see: beam tvs); BEAM_TV is set in the environment or by -t")
        for args in (["-t", "bed"], ["bed"], ["--tv=be"]):
            self.said(self.doctor(*args), "config", "commands go to", OK, "bed")

    def test_lines_that_cant_work(self):
        self.write(f'BEAM_TV=living\nBEAM_TV_living="lg {HERE} cast=yes sonos=gone"\nBEAM_TV_odd="bose {HERE}"\n'
                   f'BEAM_TV_bare="samsung"\nBEAM_TV_droid="androidtv {HERE} cast=yes api_port=70000"\n'
                   f'BEAM_TV_droid2="androidtv {HERE} pair_port=²"\nBEAM_TV_quiet="lg {HERE} cast=no"\n'
                   f'BEAM_SPEAKER_a="heos {HERE} port=0"\nBEAM_SPEAKER_b="bose {HERE}"\nBEAM_SPEAKER_c="sonos"\n')
        p = self.home.beam("doctor", "--json")
        config = [c for c in json.loads(p.stdout)["checks"] if c["group"] == "config"]
        ports = f"to a port from 1 to 65535 in {self.home.config}, or remove it for the usual one"
        self.assertEqual([(c["title"], c["status"], c["detail"], c["fix"]) for c in config[2:]], [
            ("living", WARN, "cast= is ignored on a lg TV (only androidtv takes it)", "remove cast= from BEAM_TV_living"),
            ("living", FAIL, "linked to a speaker that isn't set up: gone", "beam -t living link <speaker|none>"),
            ("odd", FAIL, "unknown kind 'bose'", "use lg, samsung, androidtv, chromecast, dlna or cec"),
            ("bare", FAIL, "no address", "beam setup"),
            ("droid", FAIL, "api_port=70000 isn't a port number, so beam won't connect", f"set api_port= {ports}"),
            ("droid2", FAIL, "pair_port=² isn't a port number, so beam won't connect", f"set pair_port= {ports}"),
            ("speaker a", FAIL, "port=0 isn't a port (1-65535)", "fix or remove port= in BEAM_SPEAKER_a"),
            ("speaker b", FAIL, "unknown kind 'bose'", "use sonos, heos or musiccast"),
            ("speaker c", FAIL, "no address", "beam setup")])
        checks = {(c["group"], c["title"]) for c in json.loads(p.stdout)["checks"]}
        for what in ("speaker a", "speaker b", "speaker c", "tv odd", "tv bare"):   # said above: not asked too
            self.assertNotIn((what, "answers"), checks)

    @unittest.skipIf(hasattr(os, "geteuid") and os.geteuid() == 0, "root can read any file")
    def test_a_config_that_cant_be_read(self):
        self.write(f'BEAM_TV_living="lg {HERE}"\n')
        self.home.config.chmod(0)
        checks = self.doctor()
        self.said(checks, "config", "config", FAIL, f"{self.home.config} isn't readable", f"chmod u+r {self.home.config}")
        self.assertIn(("tools", "jq"), checks)   # and the rest is still looked at

    def test_keys_others_can_read(self):
        self.write(f'BEAM_TV_living="lg {HERE}"\n')
        self.key("b.lg-client-key", 0o640)
        self.key("a.samsung-token", 0o604)
        self.key("living.lg-client-key")
        self.said(self.doctor(), "config", "pairing keys", FAIL, "others can read a.samsung-token, b.lg-client-key",
                  f"chmod 600 {self.home.keys}/*")

    def test_scenes_called_like_a_command(self):
        self.write(f'BEAM_TV_living="dlna {HERE}"\n')
        tube, web = self.scene("youtube"), self.scene("web")
        self.scene("movie")
        (web.parent / "vol").mkdir()   # not a scene
        checks = self.doctor()
        self.said(checks, "config", "scene youtube", WARN, "`beam youtube` is a beam command; with nothing after it, it "
                  "still runs the scene, but beam web and the MCP server hide it",
                  f"mv {tube} {tube}-scene   (then: beam youtube-scene)")
        self.said(checks, "config", "scene web", WARN, "`beam web` is a beam command, so it runs instead "
                  "(the bar's and the Mac app's scene buttons too), and beam web and the MCP server hide the scene",
                  f"mv {web} {web}-scene   (then: beam web-scene)")
        self.assertFalse({("config", "scene movie"), ("config", "scene vol")} & set(checks))

    def test_settings_from_before_beam(self):
        old = self.home.root / "config" / "media"
        old.mkdir()
        (old / "config").write_text("MEDIA_TV=lg\n")
        self.write(f'BEAM_TV_living="dlna {HERE}"\n')
        checks = self.doctor()
        self.said(checks, "config", "old settings", WARN, "~/.config/media, lgtv or samsungtv haven't been brought over to "
                  f"{self.home.config.parent} yet, so what's below may be missing TVs or keys",
                  "beam tvs   (copies them over once; the old files stay)")
        self.said(checks, "config", "commands go to", OK, "living")

    def test_a_config_only_a_shell_reads(self):
        self.write(f'ADDR=$(echo {HERE})\nBEAM_TV_living="dlna {HERE}"\nBEAM_VIDEO_DIRS="$HOME/a"\nif true; then :; fi\n')
        self.said(self.doctor(), "config", "commands go to", OK, "living")


class OnlyLooks(DoctorCase):
    def files(self):
        root = self.home.root
        return {str(p.relative_to(root)): (p.lstat().st_mode, p.lstat().st_mtime_ns, p.read_bytes() if p.is_file() else b"")
                for where in ("config", "share", "cache") for p in (root / where).rglob("*")}

    def test_nothing_changes(self):
        self.write(f'BEAM_TV_living="lg {HERE} mac=aa:bb:cc:dd:ee:ff"\nBEAM_TV_box="dlna {HERE}"\n')
        self.key("b.lg-client-key", 0o644)
        self.home.config.chmod(0o644)
        (self.home.root / "config" / "media").mkdir()
        (self.home.root / "config" / "media" / "config").write_text("MEDIA_TV=lg\n")
        before = self.files()
        self.doctor()
        self.assertEqual(self.files(), before)
        self.assertEqual([p.name for p in self.home.state.iterdir()], ["beam.log"])   # its own line: nothing moved over


class Tools(DoctorCase):
    def test_ones_that_arent_there(self):
        self.write(f'BEAM_TV_living="dlna {HERE}"\n')
        for tool in ("ffmpeg", "yt-dlp"):
            (self.home.bin / tool).unlink()
        checks = self.doctor()
        self.said(checks, "tools", "ffmpeg", WARN, "not installed; casting needs it", "install ffmpeg")
        self.said(checks, "tools", "yt-dlp", WARN, "not installed; casting web links and YouTube search need it", "install yt-dlp")
        (self.home.bin / "jq").unlink()
        c = self.doctor()[("tools", "jq")]
        self.assertEqual((c["status"], c["fix"]), (FAIL, "install jq"))
        self.assertTrue(c["detail"].startswith("not installed; "), c)

    def test_a_beam_core_from_another_beam(self):
        self.write(f'BEAM_TV_living="lg {HERE}"\n')
        script = self.home.beam_path.read_text()
        needs = int(re.search(r"(?m)^BEAM_CORE_API=(\d+)$", script).group(1))
        self.home.beam_path.write_text(script.replace(f"\nBEAM_CORE_API={needs}\n", f"\nBEAM_CORE_API={needs + 1}\n"))
        p = self.home.beam("doctor", "--json")   # (beam warns of it on stderr too)
        c = next(c for c in json.loads(p.stdout)["checks"] if c["title"] == "beam-core")
        self.assertEqual((c["status"], c["detail"], c["fix"]), (
            WARN, f"from a different Beam than beam (it offers {needs}, beam needs {needs + 1}): what it lacks fails",
            "./install.sh in Beam's checkout (it needs Go), or update Beam's package"))

    @unittest.skipUnless(LINUX, "systemd")
    def test_units_that_run_a_command_thats_gone(self):
        self.write(f'BEAM_TV_living="dlna {HERE}"\n')
        self.unit("fine.service", "[Service]\nExecStart=beam -t androidtv tv off\nExecStop=beam notify 'lgtv is gone'\n")
        both = self.unit("both.service", "[Service]\nExecStart=sh -c 'sleep 1; %h/bin/androidtv off'\nExecStop=-lgtv off\n")
        drop = self.unit("bed.service.d/override.conf", "[Service]\nExecStart=\nExecStart=/usr/bin/env A=1 samsungtv off\n")
        every = self.unit("service.d/tv.conf", "[Service]\nExecStartPre=@cectv on\n")
        self.unit("bed.service.d/notes.txt", "ExecStart=lgtv off\n")
        gone = {t: c for (g, t), c in self.doctor().items() if " runs " in t}
        of_a = "{} is gone: {} commands are beam -t <name> tv <command>"
        self.assertEqual({t: (c["status"], c["detail"]) for t, c in gone.items()}, {
            "bed.service.d/override.conf runs samsungtv": (WARN, of_a.format("samsungtv", "a Samsung TV's")),
            "both.service runs androidtv": (WARN, of_a.format("androidtv", "an Android TV's")),
            "both.service runs lgtv": (WARN, of_a.format("lgtv", "an LG TV's") + " (and lgtv devmode is beam devmode)"),
            "service.d/tv.conf runs cectv": (WARN, of_a.format("cectv", "an HDMI-CEC TV's") + " (and cectv find is beam adapters)")})
        self.assertEqual(list(gone)[0], "bed.service.d/override.conf runs samsungtv")
        for f, title in ((drop, "bed.service.d/override.conf runs samsungtv"), (both, "both.service runs lgtv"),
                         (every, "service.d/tv.conf runs cectv")):
            self.assertEqual(gone[title]["fix"], f"edit {f} to run beam instead, then: systemctl --user daemon-reload")


class Devices(DoctorCase):
    OFF_WITH_MAC = (WARN, f"{HERE} doesn't answer: off, asleep or a new address",
                    "beam -t {} tv on   (wakes it); if it's on, beam setup finds its new address")

    def test_tvs_that_are_off(self):
        self.write(f'BEAM_TV_living="lg {HERE} mac=aa:bb:cc:dd:ee:ff"\nBEAM_TV_bedroom="samsung {HERE}"\n'
                   f'BEAM_TV_cast="chromecast {HERE}"\nBEAM_SONOS_arc={HERE}\n')
        checks = self.doctor()
        unpaired = (FAIL, "no pairing key", "beam setup   (pairs it; accept the prompt on the TV)")
        self.said(checks, "tv living", "paired", *unpaired)
        self.said(checks, "tv bedroom", "paired", *unpaired)
        status, detail, fix = self.OFF_WITH_MAC
        self.said(checks, "tv living", "answers", status, detail, fix.format("living"))
        self.said(checks, "tv bedroom", "answers", FAIL, f"{HERE} doesn't answer, and with no MAC address Beam can't wake it",
                  "turn the TV on, then: beam setup   (saves its address and MAC)")
        self.said(checks, "tv cast", "answers", WARN, f"{HERE} doesn't answer: its TV is off, or it has a new address",
                  "turn its TV on; if it is, beam setup finds its new address")
        self.said(checks, "speaker arc", "answers", FAIL, f"{HERE} doesn't answer",
                  "check it's on this network; beam setup finds a new address")
        self.assertNotIn(("tv bedroom", "can be woken"), checks)
        self.assertNotIn(("tv cast", "paired"), checks)

    def test_pairing_keys(self):
        self.write(f'BEAM_TV_living="lg {HERE}"\nBEAM_TV_bed="samsung {HERE}"\nBEAM_TV_droid="androidtv {HERE}"\n')
        for name in ("living.lg-client-key", "bed.samsung-token", "androidtv-cert.pem"):
            self.key(name)
        checks = self.doctor()
        self.said(checks, "tv living", "paired", OK)
        self.said(checks, "tv bed", "paired", OK)
        self.assertEqual(checks[("tv droid", "paired")]["status"], FAIL)   # it has half of one
        self.key("androidtv-key.pem")
        self.said(self.doctor(), "tv droid", "paired", OK)

    def test_a_tv_that_answers_but_cant_be_woken(self):
        with answering() as port:
            self.write(f'BEAM_TV_droid="androidtv {HERE} api_port={port}"\n')
            checks = self.doctor()
        self.said(checks, "tv droid", "answers", OK, HERE)
        self.said(checks, "tv droid", "can be woken", WARN, "no MAC address saved, so `beam tv on` can't wake it from standby",
                  "run beam setup while the TV is on")
        self.assertNotIn(("config", "droid"), checks)

    def test_an_android_tvs_port_that_isnt_one(self):
        self.write(f'BEAM_TV_droid="androidtv {HERE} api_port=x"\n')
        self.said(self.doctor(), "tv droid", "answers", SKIP, "its api_port= isn't a port number (see config)")

    def test_network_debugging(self):
        self.write(f'BEAM_TV_droid="androidtv {HERE} adb=1"\nBEAM_TV_plain="androidtv {HERE}"\n')
        checks = self.doctor()   # (an adb that's a tripwire: it isn't run)
        self.said(checks, "tv droid", "network debugging", OK, "adb installed; beam -t droid tv adb status checks the TV")
        self.assertNotIn(("tv plain", "network debugging"), checks)
        (self.home.bin / "adb").unlink()
        self.said(self.doctor(), "tv droid", "network debugging", WARN, "adb=1 is set but adb isn't installed, so shot, peek, "
                  "the installed apps and what's playing don't work",
                  "install adb: android-tools (Arch, Nix), android-platform-tools (Homebrew), adb (Debian, Ubuntu)")

    @unittest.skipUnless(LINUX, "HDMI-CEC needs Linux")
    def test_hdmi_cec(self):
        self.write('BEAM_TV_desk="cec /dev/null"\nBEAM_TV_gone="cec /dev/cec-none"\nBEAM_TV_rpi="cec RPI"\n')
        checks = self.doctor()   # (a cec-client that's a tripwire: it isn't run)
        self.said(checks, "tv desk", "cec-client", OK)
        self.said(checks, "tv desk", "adapter", OK, "/dev/null")
        self.said(checks, "tv gone", "adapter", FAIL, "/dev/cec-none isn't there", "plug the adapter in (or the HDMI cable, "
                  "for a graphics card with CEC); beam adapters lists them")
        self.said(checks, "tv rpi", "adapter", SKIP, "RPI: checked when it's used")
        (self.home.bin / "cec-client").unlink()
        self.said(self.doctor(), "tv desk", "cec-client", FAIL, "not installed; HDMI-CEC needs it",
                  "install libcec (Arch: pacman -S libcec; Debian, Ubuntu: apt install cec-utils)")

    @unittest.skipUnless(LINUX, "a full queue drops what comes next on Linux")
    def test_tvs_that_never_answer_cost_one_wait(self):
        with contextlib.ExitStack() as s:
            ports = [s.enter_context(silent()) for _ in range(6)]
            self.write("".join(f'BEAM_TV_t{i}="androidtv {HERE} api_port={p}"\n' for i, p in enumerate(ports)))
            t = time.monotonic()
            checks = self.doctor()
            took = time.monotonic() - t
        self.assertEqual({checks[(f"tv t{i}", "answers")]["status"] for i in range(6)}, {FAIL})
        self.assertGreater(took, 1.4)
        self.assertLess(took, 6)


class Casting(DoctorCase):
    def setUp(self):
        super().setUp()
        self.write(f'BEAM_TV_box="dlna {HERE}"\nBEAM_TV_desk="cec auto"\n')
        self.dir = self.home.root / "run" / "cast"

    def test_the_cast_service(self):
        self.dir.mkdir(mode=0o700)
        with socket.socket(socket.AF_UNIX) as s:
            s.bind(str(self.dir / "control.sock"))
            s.listen(1)
            self.said(self.doctor(), "casting", "cast service", OK, "running")
        # one that ended, its socket still there
        self.said(self.doctor(), "casting", "cast service", OK, "not running; it starts with the next cast")

    def test_a_folder_cast_wont_use(self):
        self.dir.write_text("not a folder")
        self.said(self.doctor(), "casting", "cast service", FAIL, f"won't use {self.dir}: it isn't a directory. Remove it, "
                  "or set XDG_RUNTIME_DIR.", "remove that folder, or set XDG_RUNTIME_DIR")

    @unittest.skipUnless(LINUX, "ufw")
    def test_ufw_thats_off(self):
        self.home.stub("ufw", "exit 99")
        self.home.stub("systemctl", '[ "$*" = "is-active -q ufw" ] || echo "$*" >>"$HOME/odd"; exit 3')
        self.said(self.doctor(), "casting", "firewall", OK, "ufw isn't running, so nothing is blocked")
        self.assertFalse((self.home.root / "odd").exists())


@unittest.skipUnless(LINUX, "the wireless screen needs Linux")
class Screen(DoctorCase):
    def setUp(self):
        super().setUp()
        for tool in ("sunshine", "hyprctl"):
            self.home.stub(tool, f'echo {tool} >>"$HOME/odd"; exit 99')
        self.addCleanup(lambda: self.assertFalse((self.home.root / "odd").exists(), "doctor ran the screen's programs"))
        self.write(f'BEAM_TV_tv="lg {HERE}"\n')

    @contextlib.contextmanager
    def lg(self, reply):
        handler = type("Handler", (LGServer,), {"reply": reply, "asked": []})
        with http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler) as srv:
            threading.Thread(target=srv.serve_forever, daemon=True).start()
            self.home.env["LGTV_DEVMODE_URL"] = f"http://127.0.0.1:{srv.server_port}"
            try:
                yield handler
            finally:
                srv.shutdown()

    def test_which_tvs_it_is_for(self):
        for kind, why in (("samsung", "needs an LG or Android TV"), ("dlna", "needs an LG or Android TV")):
            self.write(f'BEAM_TV_tv="{kind} {HERE}"\n')
            self.said(self.doctor(), "screen", "wireless screen", SKIP, why)
        self.write(f'BEAM_TV_tv="androidtv {HERE}"\n')
        checks = self.doctor()
        self.said(checks, "screen", "sunshine", OK)
        self.said(checks, "screen", "hyprland", OK, "installed, so extend and mirror both work")
        self.said(checks, "screen", "moonlight on the TV", SKIP, "the doctor doesn't ask the TV",
                  "beam screen setup   (checks Moonlight and the pairing, and pairs)")
        self.assertNotIn(("screen", "developer mode on tv"), checks)
        (self.home.bin / "hyprctl").unlink()
        self.said(self.doctor(), "screen", "hyprland", WARN, "not installed, so beam screen extend and mirror won't work")

    def test_developer_mode(self):
        title = "developer mode on tv"
        with self.lg({"result": "success", "errorMsg": "31:12:00"}) as lg:
            self.said(self.doctor(), "screen", title, WARN, "no Developer Mode token saved, so Beam can't renew the session "
                      "automatically; when it runs out, the TV removes Moonlight", "beam -t tv devmode fetch")
            self.assertEqual(lg.asked, [])
            self.key("tv.lg-devmode-token", text="validToken123\n")
            self.said(self.doctor(), "screen", title, OK, "Developer Mode session: 31:12:00 remaining")
            self.assertEqual(len(lg.asked), 1)
            self.assertIn("/secure/CheckDevModeSession.dev?", lg.asked[0])   # never the one that renews
        with self.lg({"result": "fail", "errorMsg": "INVALID_SESSION"}):
            self.said(self.doctor(), "screen", title, FAIL, "lgtv: LG refused the Developer Mode token (INVALID_SESSION)",
                      "turn Developer Mode on again on the TV, reinstall Moonlight, then: beam -t tv devmode fetch")
        with self.lg({"result": "success", "errorMsg": "8:00:00"}):   # what the config sets counts (a proxy, say)
            self.write(f'BEAM_TV_tv="lg {HERE}"\nLGTV_DEVMODE_URL={self.home.env.pop("LGTV_DEVMODE_URL")}\n')
            self.said(self.doctor(), "screen", title, OK, "Developer Mode session: 8:00:00 remaining")
        self.write(f'BEAM_TV_tv="lg {HERE}"\n')
        self.home.env["LGTV_DEVMODE_URL"] = "http://127.0.0.1:9"   # nothing there: that says nothing of the session
        c = self.doctor()[("screen", title)]
        self.assertEqual((c["status"], c["fix"]), (WARN, "try again later: beam doctor"))
        self.assertRegex(c["detail"], r"^couldn't check the session with LG \(lgtv: couldn't reach developer\.lge\.com \(.*\)\)$")
        token = self.home.keys / "tv.lg-devmode-token"
        with self.lg({"result": "success", "errorMsg": "8:00:00"}) as lg:
            self.key("tv.lg-devmode-token", text="short\n")
            self.said(self.doctor(), "screen", title, FAIL,
                      f"lgtv: {token} doesn't look like an LG Developer Mode token; "
                      "run `beam tv devmode fetch` (after adding the TV in `beam tv devmode gui`) "
                      "or `beam tv devmode set <token>`",
                      "beam -t tv devmode fetch")
            self.said(self.doctor(env={**self.home.env, "LGTV_DEVMODE_TOKEN": "short"}), "screen", title, FAIL,
                      "lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; "
                      "unset LGTV_DEVMODE_TOKEN or set it to the token",
                      "unset LGTV_DEVMODE_TOKEN, or set it to the token")
            token.unlink()
            token.mkdir()
            c = self.doctor()[("screen", title)]
            self.assertEqual((c["status"], c["fix"]), (FAIL, f"check permissions on {token}"))
            self.assertIn(str(token), c["detail"])
            token.rmdir()
            if os.geteuid() != 0:
                self.home.keys.chmod(0)
                try:
                    c = self.doctor()[("screen", title)]
                    self.assertEqual((c["status"], c["fix"]), (FAIL, f"check permissions on {token}"))
                    self.assertIn(str(token), c["detail"])
                finally:
                    self.home.keys.chmod(0o700)
            self.assertEqual(lg.asked, [])


class Log(DoctorCase):
    def test_the_last_days_errors(self):
        self.home.state.mkdir(parents=True)
        now, old = (time.strftime("%Y-%m-%dT%H:%M:%S.000+0000", time.gmtime(time.time() - ago)) for ago in (60, 90000))
        (self.home.state / "beam.log.1").write_text(f"{old} cast ERROR [1] long ago\n{now} cast ERROR [1] rotated out\n")
        self.home.log.write_text(f"{now} cast INFO [2] playing\n{now} cast ERROR [2] crashed: no such thing\n"
                                 f"{now} cast ERROR [2] trace: line 3 in f\n")
        checks = [c for c in json.loads(self.home.beam("doctor", "--json").stdout)["checks"] if c["group"] == "log"]
        at = f"error at {now[11:19]}"
        fix = "beam logs --level ERROR"
        self.assertEqual([tuple(c.values())[1:] for c in checks], [
            (OK, "log", f"{self.home.log}  (beam logs; beam logs --bundle for a bug report)", ""),
            (WARN, at, "cast: [1] rotated out", fix), (WARN, at, "cast: [2] crashed: no such thing", fix)])

    def test_only_the_last_three(self):
        self.home.state.mkdir(parents=True)
        now = time.strftime("%Y-%m-%dT%H:%M:%S.000+0000", time.gmtime())
        self.home.log.write_text("".join(f"{now} cast ERROR [2] number {i}\n" for i in range(5)))
        details = [c["detail"] for c in json.loads(self.home.beam("doctor", "--json").stdout)["checks"] if c["status"] == WARN
                   and c["group"] == "log"]
        self.assertEqual(details, [f"cast: [2] number {i}" for i in (2, 3, 4)])


if __name__ == "__main__":
    unittest.main()
