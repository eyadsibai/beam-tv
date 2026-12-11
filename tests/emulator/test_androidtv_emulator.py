"""`androidtv` and `beam` against a real Google TV (an emulator), checked from inside it with adb.

See conftest.py for how to run it. The tests share one pairing and run in file order.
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
    """A scratch config with the emulator as the only TV, and the worktree's tools first on PATH."""
    base = pathlib.Path(tempfile.mkdtemp(prefix="beam-emulator-"))
    line = subprocess.run([str(EMULATOR), "config"], capture_output=True, text=True, check=True).stdout.strip()
    m = re.fullmatch(r'BEAM_TV_emulator="androidtv (\S+)(.*)"', line)
    assert m and m.group(1) in LOCAL, f"the emulator's config line must point at 127.0.0.1: {line}"
    (base / "config" / "beam").mkdir(parents=True)
    (base / "config" / "beam" / "config").write_text(f"BEAM_TV=emulator\n{line}\n")
    stubs = base / "stubs"
    stubs.mkdir()
    # beam status asks tv-screen too; it mustn't touch this machine's displays, so the stub
    # comes before BIN (which has the real tv-screen) on PATH
    (stubs / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
    (stubs / "tv-screen").chmod(0o755)
    e = {k: v for k, v in os.environ.items()
         if k not in ("BEAM_TV", "ANDROIDTV_HOST", "BEAM_SONOS", "CAST_HOST")}
    e |= {"XDG_CONFIG_HOME": str(base / "config"), "XDG_STATE_HOME": str(base / "state"),
          "PATH": f"{stubs}:{BIN}:{os.environ['PATH']}", "BEAM_NO_DISCOVERY": "1"}
    yield e
    shutil.rmtree(base, ignore_errors=True)


def atv(env, *args, **kw):
    conf = (pathlib.Path(env["XDG_CONFIG_HOME"]) / "beam" / "config").read_text()
    tvs = re.findall(r"^BEAM_TV_\w+=[\"']?(.*?)[\"']?$", conf, re.M)
    assert tvs and all(re.fullmatch(r"androidtv 127\.0\.0\.1( .*)?", t) for t in tvs), f"only the emulator: {conf}"
    return run([str(BIN / "androidtv"), *args], env, **kw)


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
    p = Live([str(BIN / "androidtv"), "pair"], env)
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
    out = atv(paired, "status").stdout
    assert re.search(r"^tv: +.+$", out, re.M), out
    assert re.search(r"^power: +Active$", out, re.M), out
    assert re.search(r"^app: +([\w.]+|\?)$", out, re.M), out
    assert re.search(r"^volume: +\d+", out, re.M), out


def test_keys_move_focus_and_change_activity(paired):
    open_settings()
    before = wait_until("a focused view in Settings", focused)
    atv(paired, "key", "DOWN")
    wait_until("DOWN to move the focus", lambda: (f := focused()) and f != before)
    atv(paired, "key", "UP")
    wait_until("UP to move it back", lambda: focused() == before)
    atv(paired, "key", "BACK")
    wait_until("BACK to leave Settings", lambda: resumed() not in ("", SETTINGS))
    open_settings()
    atv(paired, "key", "HOME")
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
    atv(paired, "app", "youtube")
    wait_until("YouTube in front", lambda: resumed() == YOUTUBE, timeout=30)
    wait_until("status to report it", lambda: YOUTUBE in atv(paired, "status").stdout)
    home()


def test_an_app_the_tv_cant_open(paired):
    """An app that isn't there: the Play Store's page for it, or, with no Play Store to take
    the link, a failure that says so (it used to print the library's log line and exit 0)."""
    home()
    r = atv(paired, "app", "com.example.not.installed", check=False)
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
    atv(paired, "type", "beam test")
    wait_until("the text in the field",
               lambda: any("beam test" in n.get("text", "") for n in ui() if n.get("class") == "android.widget.EditText"))
    home()


def center(bounds):
    x1, y1, x2, y2 = map(int, re.findall(r"\d+", bounds))
    return (x1 + x2) // 2, (y1 + y2) // 2


def test_volume_and_mute(paired):
    start = int(atv(paired, "vol").stdout.strip())
    target = 5 if start != 5 else 8
    assert atv(paired, "vol", str(target), timeout=90).stdout.strip() == str(target)
    assert wait_until("the TV's volume to change", lambda: music_volume()[0] not in (None, start) and music_volume())
    atv(paired, "vol", "up")
    wait_until("vol up", lambda: int(atv(paired, "vol").stdout.strip()) == target + 1)
    atv(paired, "mute")
    wait_until("muted", lambda: music_volume()[1])
    assert "(muted)" in atv(paired, "status").stdout
    atv(paired, "unmute")
    wait_until("unmuted", lambda: not music_volume()[1])
    assert "(muted)" not in atv(paired, "status").stdout


def test_beam_status_json(paired):
    out = run([str(BIN / "beam"), "-t", "emulator", "status", "--json"], paired, timeout=90).stdout
    tv = json.loads(out)["tv"]
    st = atv(paired, "status", check=False)
    assert (tv["id"], tv["backend"], tv["reachable"], tv["on"]) == ("emulator", "androidtv", True, True), \
        (tv, st.returncode, st.stdout, st.stderr)
    assert isinstance(tv["volume"], int) and tv["app"], tv


def test_pipe(paired):
    """The bar remote's session: ready, then the power and the app, then keys as they come."""
    open_settings()
    p = Live([str(BIN / "androidtv"), "pipe"], paired)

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


def test_off_and_on(paired):
    """Last: standby and back. The emulator's power state is the power manager's wakefulness."""
    atv(paired, "off")
    wait_until("standby", lambda: wakefulness() in ("Asleep", "Dozing"), timeout=30)
    r = atv(paired, "status", check=False)
    assert r.returncode != 0 and "Standby" in r.stdout, (r.stdout, r.stderr)
    atv(paired, "on", timeout=60)
    wait_until("awake", lambda: wakefulness() == "Awake", timeout=30)
    wait_until("status to say Active", lambda: atv(paired, "status", check=False).returncode == 0, timeout=30)
