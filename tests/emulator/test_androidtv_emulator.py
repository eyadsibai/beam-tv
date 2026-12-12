"""`beam` against a real Google TV (an emulator), checked from inside it with adb.

See conftest.py for how to run it. The tests share one pairing and run in file order.

Every command is a top-level `beam` command (beam status, key, app, type, vol, mute, pipe,
off, on: the ones the bash beam offers beam-core), as in the contract tests (tests/contract),
run both ways:

  BEAM_IMPL=python (the default)  the bash beam alone (BEAM_NO_CORE=1), which runs androidtv
  BEAM_IMPL=go                    the bash beam with beam-core beside it ($BEAM_CORE, or built
                                  here), through a shim that logs each run: every command
                                  checks beam-core was asked. Until beam-core has an androidtv
                                  driver (Go core phase 5, #100) it hands them back to bash.

Pairing is `beam tv pair`, which the bash beam keeps to itself.

BEAM_EMULATOR_HOME keeps the scratch config (and so the pairing) in that folder between
runs: CI pairs with the Python run, then drives the TV with the Go one on the same
certificate, which is what proves the two share it.
"""
import json
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import threading
import time

import pytest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

pytestmark = pytest.mark.emulator

ROOT = pathlib.Path(__file__).resolve().parents[2]
BIN = ROOT / ".local" / "bin"
IMPL = os.environ.get("BEAM_IMPL", "python")
if IMPL not in ("python", "go"):
    raise SystemExit(f"BEAM_IMPL must be python or go, not {IMPL!r}")
EMULATOR = ROOT / "scripts" / "android-tv-emulator"
LOCAL = {"127.0.0.1", "localhost", "::1"}
SETTINGS = "com.android.tv.settings"
YOUTUBE = "com.google.android.youtube.tv"


def run(argv, env, timeout=60, input=None, check=True):
    p = subprocess.run(argv, check=False, env=env, input=input, capture_output=True, text=True, timeout=timeout)
    if check and p.returncode != 0:
        raise AssertionError(f"{argv[0]} {argv[1:]} exited {p.returncode}\nstdout: {p.stdout}\nstderr: {p.stderr}")
    return p


class PollTimeout(AssertionError):
    """wait_until ran out of time: what wait_until_or_none turns into None. A command that
    fails on the way (run's AssertionError) isn't one, and still fails the test."""


def wait_until(what, fn, timeout=20, every=0.5):
    """Poll fn() until it returns something truthy; fail naming `what` and the last value."""
    end, last = time.monotonic() + timeout, None
    while time.monotonic() < end:
        last = fn()
        if last:
            return last
        time.sleep(every)
    raise PollTimeout(f"timed out waiting for {what} (last: {last!r})")


@pytest.fixture(scope="session")
def env():
    """A scratch config with the emulator as the only TV, beam installed in a scratch folder (with
    beam-core beside it for BEAM_IMPL=go), and the worktree's tools first on PATH."""
    keep = os.environ.get("BEAM_EMULATOR_HOME")
    base = pathlib.Path(keep) if keep else pathlib.Path(tempfile.mkdtemp(prefix="beam-emulator-"))
    line = subprocess.run([str(EMULATOR), "config"], capture_output=True, text=True, check=True).stdout.strip()
    m = re.fullmatch(r'BEAM_TV_emulator="androidtv (\S+)(.*)"', line)
    assert m and m.group(1) in LOCAL, f"the emulator's config line must point at 127.0.0.1: {line}"
    conf = base / "config" / "beam" / "config"
    conf.parent.mkdir(parents=True, exist_ok=True)
    if not conf.exists():   # a kept one is the earlier run's, as pairing left it
        conf.write_text(f"BEAM_TV=emulator\n{line}\n")
    stubs = base / "stubs"
    stubs.mkdir(exist_ok=True)
    # beam status asks tv-screen too; it mustn't touch this machine's displays, so the stub
    # comes before BIN (which has the real tv-screen) on PATH
    (stubs / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
    (stubs / "tv-screen").chmod(0o755)
    install = base.resolve() / f"install-{IMPL}"   # as beam's readlink -f sees it
    shutil.rmtree(install, ignore_errors=True)
    (install / "bin").mkdir(parents=True)
    (install / "share").mkdir()
    (install / "share" / "beam").symlink_to(ROOT / ".local" / "share" / "beam")
    beam = install / "bin" / "beam"
    shutil.copy2(BIN / "beam", beam)
    core_log = install / "beam-core-runs"
    if IMPL == "go":
        # a shim that notes each run, then runs the real one
        shim = install / "bin" / "beam-core"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{core_log}"\nexec "{beam_core(base)}" "$@"\n')
        shim.chmod(0o755)
        os.utime(beam, (0, 0))   # beam doesn't run a beam-core older than itself
    e = {k: v for k, v in os.environ.items()
         if k not in ("BEAM_TV", "ANDROIDTV_HOST", "BEAM_SONOS", "CAST_HOST", "BEAM_NO_CORE")}
    e |= {"XDG_CONFIG_HOME": str(base / "config"), "XDG_STATE_HOME": str(base / "state"),
          "PATH": f"{stubs}:{BIN}:{os.environ['PATH']}", "BEAM_NO_DISCOVERY": "1", "BEAM_BIN": str(beam),
          "BEAM_TEST_CORE_LOG": str(core_log)}
    if IMPL == "python":
        e["BEAM_NO_CORE"] = "1"
    yield e
    if not keep:
        shutil.rmtree(base, ignore_errors=True)
    else:
        shutil.rmtree(install, ignore_errors=True)


def beam_core(base):
    """$BEAM_CORE, or beam-core built from core/ into base."""
    if os.environ.get("BEAM_CORE"):
        return os.path.abspath(os.environ["BEAM_CORE"])
    out = base / "beam-core"
    subprocess.run(["go", "build", "-o", str(out), "./cmd/beam-core"], cwd=ROOT / "core", check=True, timeout=600)
    return out


def only_the_emulator(env):
    conf = (pathlib.Path(env["XDG_CONFIG_HOME"]) / "beam" / "config").read_text()
    tvs = re.findall(r"^BEAM_TV_\w+=[\"']?(.*?)[\"']?$", conf, re.M)
    assert tvs and all(re.fullmatch(r"androidtv 127\.0\.0\.1( .*)?", t) for t in tvs), f"only the emulator: {conf}"


def core_runs(env):
    try:
        return pathlib.Path(env["BEAM_TEST_CORE_LOG"]).read_text().splitlines()
    except FileNotFoundError:
        return []


def asked_core(env, args):
    """With BEAM_IMPL=go, beam-core ran for this command (whatever it then did with it)."""
    if IMPL == "go":
        assert core_runs(env), f"beam {' '.join(args)}: beam-core never ran"


def beam(env, *args, **kw):
    """beam <args>, with the config's only TV the emulator at 127.0.0.1; with BEAM_IMPL=go, a
    command the bash beam offers beam-core must reach it (core=False: one it keeps)."""
    core = kw.pop("core", True)
    only_the_emulator(env)
    pathlib.Path(env["BEAM_TEST_CORE_LOG"]).unlink(missing_ok=True)
    r = run([env["BEAM_BIN"], *args], env, **kw)
    if core:
        asked_core(env, args)
    return r


def on(r):
    """beam status: the TV is on (beam status exits 0 in standby too, unlike beam tv status)."""
    return r.returncode == 0 and re.search(r"^power: +Active$", r.stdout, re.M) is not None


def adb(*args, timeout=30):
    return run([str(EMULATOR), "adb", *args], os.environ.copy(), timeout=timeout).stdout.replace("\r", "")


def shell(cmd, timeout=30):
    return adb("shell", cmd, timeout=timeout)


def front():
    """The activity in front ("package/.Activity"), from the activity manager."""
    out = shell("dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity|ResumedActivity:'")
    m = re.search(r"\{\S+ \S+ ([\w.]+/[\w.$]+)", out)
    return m.group(1) if m else ""


def resumed():
    """The package of the activity in front."""
    return front().partition("/")[0]


def open_settings():
    """Settings in front, opened over adb (a setup step, not what's tested)."""
    shell("am start -a android.settings.SETTINGS")
    wait_until("Settings in front", lambda: resumed() == SETTINGS)


def installed(pkg):
    return f"package:{pkg}" in shell(f"pm list packages {pkg}").split()


def ui():
    """The screen's view tree as (attributes) dicts, from uiautomator."""
    for _ in range(5):
        if "dumped" in shell("uiautomator dump /data/local/tmp/beam-test.xml 2>&1", timeout=60).lower():
            xml = shell("cat /data/local/tmp/beam-test.xml")
            return [dict(re.findall(r'([\w-]+)="([^"]*)"', n)) for n in re.findall(r"<node [^>]*>", xml)]
        time.sleep(1)
    raise AssertionError("uiautomator couldn't dump the screen")


def focused():
    nodes = [n for n in ui() if n.get("focused") == "true"]
    return (nodes[-1].get("resource-id", ""), nodes[-1].get("text", ""), nodes[-1].get("bounds", "")) if nodes else None


def music_volume():
    """(index, muted) of STREAM_MUSIC, from the audio service."""
    out = shell("dumpsys audio")
    block = out[out.index("- STREAM_MUSIC:"):]
    block = block[:block.index("- STREAM_", 5)] if "- STREAM_" in block[5:] else block
    muted = re.search(r"Muted: (\w+)", block)
    index = re.search(r"streamVolume:\s*(\d+)", block) or re.search(r"Current: .*?\b(?:\d+ \(\w+\)|speaker): (\d+)", block)
    return (int(index.group(1)) if index else None, bool(muted and muted.group(1) == "true"))


def wakefulness():
    m = re.search(r"mWakefulness=(\w+)", shell("dumpsys power"))
    return m.group(1) if m else ""


def home():
    shell("input keyevent KEYCODE_HOME")
    wait_until("the home screen", lambda: "launcher" in front().lower() or "home" in front().lower())


class Live:
    """A running command whose output is collected as it comes (a thread reads the pipe, so
    nothing waits on Python's buffering)."""

    def __init__(self, argv, env):
        self.p = subprocess.Popen(argv, env=env | {"PYTHONUNBUFFERED": "1"}, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.out, self.err = b"", b""
        for name in ("out", "err"):
            threading.Thread(target=self._read, args=(name,), daemon=True).start()

    def _read(self, name):
        pipe = self.p.stdout if name == "out" else self.p.stderr
        while chunk := os.read(pipe.fileno(), 4096):
            setattr(self, name, getattr(self, name) + chunk)

    def text(self):
        return self.out.decode(errors="replace")

    def wait_for(self, what, pred, timeout=60):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if pred(self.text()):
                return
            if self.p.poll() is not None:
                time.sleep(0.3)  # the last output
                if pred(self.text()):
                    return
                break
            time.sleep(0.2)
        raise AssertionError(f"no {what}; stdout: {self.text()!r} stderr: {self.err.decode(errors='replace')!r}")

    def send(self, line):
        self.p.stdin.write(line.encode() + b"\n")
        self.p.stdin.flush()

    def stop(self):
        """End it if it's still running (a failed test mustn't leave it behind)."""
        if self.p.poll() is None:
            self.p.kill()
            self.p.wait(timeout=10)

    def finish(self, timeout=30):
        self.p.stdin.close()
        self.p.wait(timeout=timeout)
        time.sleep(0.3)
        return self.p.returncode


@pytest.fixture(scope="session")
def paired(env):
    """Pair once, reading the code off the emulator's screen as a person would."""
    if wakefulness() != "Awake":
        shell("input keyevent KEYCODE_WAKEUP")
    keys = pathlib.Path(env["XDG_CONFIG_HOME"]) / "beam" / "keys" / "androidtv-cert.pem"
    if keys.exists() and on(beam(env, "status", check=False, timeout=90)):
        return env   # paired by an earlier run (BEAM_EMULATOR_HOME): this one drives the TV with it
    only_the_emulator(env)
    p = Live([env["BEAM_BIN"], "tv", "pair"], env)
    try:
        p.wait_for("code prompt", lambda o: "code:" in o, timeout=180)  # the first run fetches its libraries
        code = run([str(EMULATOR), "pair-code", "30"], os.environ.copy(), timeout=60).stdout.strip()
        assert re.fullmatch(r"[0-9A-F]{6}", code), code
        p.send(code)
        p.wait_for("paired.", lambda o: "paired." in o)
        assert p.finish() == 0, p.text()
    finally:
        p.stop()
    conf = (pathlib.Path(env["XDG_CONFIG_HOME"]) / "beam" / "config").read_text()
    assert "BEAM_TV=emulator" in conf, conf  # pairing kept the emulator's entry
    return env


def test_status(paired):
    # The TV doesn't always say which app is in front on a new connection ("app: ?"); the
    # emulator sometimes never did, so the app is checked in test_app_by_name instead
    out = beam(paired, "status").stdout
    assert re.search(r"^tv: +.+$", out, re.M), out
    assert re.search(r"^power: +Active$", out, re.M), out
    assert re.search(r"^app: +([\w.]+|\?)$", out, re.M), out
    assert re.search(r"^volume: +\d+", out, re.M), out


def test_keys_move_focus_and_change_activity(paired):
    open_settings()
    before = wait_until("a focused view in Settings", focused)
    beam(paired, "key", "DOWN")
    wait_until("DOWN to move the focus", lambda: (f := focused()) and f != before)
    beam(paired, "key", "UP")
    wait_until("UP to move it back", lambda: focused() == before)
    beam(paired, "key", "BACK")
    wait_until("BACK to leave Settings", lambda: resumed() not in ("", SETTINGS))
    open_settings()
    beam(paired, "key", "HOME")
    wait_until("HOME to leave Settings", lambda: resumed() not in ("", SETTINGS))


def play_store_launches():
    """Can the TV open an app by package? It hands market://launch links to the Play Store."""
    out = shell("pm resolve-activity --brief -a android.intent.action.VIEW -d 'market://launch?id=" + YOUTUBE + "'")
    return "com.android.vending/" in out


def test_app_by_name(paired):
    if not installed(YOUTUBE):
        pytest.skip("YouTube isn't installed in this image")
    if not wait_until_or_none(play_store_launches, timeout=45):
        pytest.skip("the Play Store doesn't take market://launch links on this emulator yet")
    home()
    beam(paired, "app", "youtube")
    wait_until("YouTube in front", lambda: resumed() == YOUTUBE, timeout=30)
    wait_until("status to report it", lambda: YOUTUBE in beam(paired, "status").stdout)
    home()


def test_an_app_the_tv_cant_open(paired):
    """An app that isn't there: the Play Store's page for it, or, with no Play Store to take
    the link, a failure that says so (it used to print the library's log line and exit 0)."""
    home()
    r = beam(paired, "app", "com.example.not.installed", check=False)
    if r.returncode == 0:
        wait_until("the Play Store", lambda: resumed() == "com.android.vending")
    else:
        assert "couldn't open com.example.not.installed" in r.stderr, (r.stdout, r.stderr)
    home()


def wait_until_or_none(fn, timeout=20, every=2):
    try:
        return wait_until("it", fn, timeout=timeout, every=every)
    except PollTimeout:
        return None


def test_type_into_a_search_field(paired):
    # The TV's own search box (Settings' Wi-Fi "add network" box on images without one)
    home()
    shell("input keyevent KEYCODE_SEARCH")
    time.sleep(3)
    field = [n for n in ui() if n.get("class") == "android.widget.EditText"]
    if not field:
        pytest.skip(f"no text field after SEARCH on this image (in front: {resumed()})")
    shell(f"input tap {' '.join(map(str, center(field[0]['bounds'])))}")
    time.sleep(1)
    beam(paired, "type", "beam test")
    wait_until("the text in the field",
               lambda: any("beam test" in n.get("text", "") for n in ui() if n.get("class") == "android.widget.EditText"))
    home()


def center(bounds):
    x1, y1, x2, y2 = map(int, re.findall(r"\d+", bounds))
    return (x1 + x2) // 2, (y1 + y2) // 2


def test_volume_and_mute(paired):
    start = int(beam(paired, "vol").stdout.strip())
    target = 5 if start != 5 else 8
    assert beam(paired, "vol", str(target), timeout=90).stdout.strip() == str(target)
    assert wait_until("the TV's volume to change", lambda: music_volume()[0] not in (None, start) and music_volume())
    beam(paired, "vol", "up")
    wait_until("vol up", lambda: int(beam(paired, "vol").stdout.strip()) == target + 1)
    beam(paired, "mute")
    wait_until("muted", lambda: music_volume()[1])
    assert "(muted)" in beam(paired, "status").stdout
    beam(paired, "unmute")
    wait_until("unmuted", lambda: not music_volume()[1])
    assert "(muted)" not in beam(paired, "status").stdout


def test_beam_status_json(paired):
    out = beam(paired, "-t", "emulator", "status", "--json", timeout=90).stdout
    got = json.loads(out)["tv"]
    st = beam(paired, "status", check=False)
    assert (got["id"], got["backend"], got["reachable"], got["on"]) == ("emulator", "androidtv", True, True), \
        (got, st.returncode, st.stdout, st.stderr)
    assert isinstance(got["volume"], int) and got["app"], got


def test_pipe(paired):
    """The bar remote's session: ready, then the power and the app, then keys as they come."""
    open_settings()
    only_the_emulator(paired)
    pathlib.Path(paired["BEAM_TEST_CORE_LOG"]).unlink(missing_ok=True)
    p = Live([paired["BEAM_BIN"], "pipe"], paired)

    def events():
        return [json.loads(line) for line in p.text().split("\n")[:-1] if line.strip()]

    def seen(pred):
        return lambda _out: any(pred(e) for e in events())

    try:
        p.wait_for("ready", seen(lambda e: e.get("ready")))
        p.wait_for("power Active", seen(lambda e: e.get("power") == "Active"))
        p.wait_for("app Settings", seen(lambda e: e.get("app") == SETTINGS))
        p.send("key HOME")
        p.wait_for("another app after HOME", seen(lambda e: e.get("app") not in (None, SETTINGS)))
        wait_until("HOME from the pipe", lambda: resumed() != SETTINGS)
    finally:
        rc = p.finish()
    assert rc == 0, p.err
    asked_core(paired, ("pipe",))


def test_off_and_on(paired):
    """Last: standby and back. The emulator's power state is the power manager's wakefulness."""
    beam(paired, "off")
    wait_until("standby", lambda: wakefulness() in ("Asleep", "Dozing"), timeout=30)
    r = beam(paired, "status", check=False)
    assert r.returncode == 0 and re.search(r"^power: +Standby$", r.stdout, re.M), (r.stdout, r.stderr)
    beam(paired, "on", timeout=60)
    wait_until("awake", lambda: wakefulness() == "Awake", timeout=30)
    wait_until("status to say Active", lambda: on(beam(paired, "status", check=False)), timeout=30)
