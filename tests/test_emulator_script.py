"""scripts/android-tv-emulator, the parts that run without an emulator."""
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

SCRIPT = pathlib.Path(__file__).resolve().parent.parent / "scripts" / "android-tv-emulator"


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class ChecksumTests(unittest.TestCase):
    def sha1(self, tools, stubs=()):
        """`_sha1` of a file, with only `tools` (from this machine) and `stubs` on PATH."""
        with tempfile.TemporaryDirectory() as d:
            bin_ = pathlib.Path(d, "bin")
            bin_.mkdir()
            for t in ("uname", "dirname", "cut", *tools):
                os.symlink(shutil.which(t), bin_ / t)
            for name, body in stubs:
                (bin_ / name).write_text(f"#!{shutil.which('bash')}\n{body}\n")
                (bin_ / name).chmod(0o755)
            f = pathlib.Path(d, "f")
            f.write_text("beam\n")
            return subprocess.run([shutil.which("bash"), str(SCRIPT), "_sha1", str(f)], capture_output=True,
                                  text=True, env={"PATH": str(bin_), "HOME": d}, check=False)

    @unittest.skipUnless(shutil.which("sha1sum"), "needs sha1sum")
    def test_sha1sum(self):
        want = subprocess.run(["sha1sum"], input="beam\n", capture_output=True, text=True, check=True).stdout.split()[0]
        self.assertEqual(self.sha1(["sha1sum"]).stdout.strip(), want)

    def test_shasum_where_there_is_no_sha1sum(self):
        # macOS has shasum, not sha1sum
        r = self.sha1([], [("shasum", '[ "$1 $2" = "-a 1" ] && echo "abc123  $3"')])
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "abc123"), r.stderr)

    def test_neither(self):
        r = self.sha1([])
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no sha1sum or shasum", r.stderr)


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class HelpTests(unittest.TestCase):
    def test_help_lists_the_commands_and_the_settings(self):
        out = subprocess.run([shutil.which("bash"), str(SCRIPT), "--help"], capture_output=True, text=True,
                             check=True, env={**os.environ, "HOME": tempfile.gettempdir()}).stdout
        self.assertIn("android-tv-emulator pair-code", out)
        names = [ln.split("=")[0].strip("# ") for ln in SCRIPT.read_text().splitlines()
                 if ln.startswith("#   BEAM_ATV_")]
        self.assertGreater(len(names), 5)
        for name in names:
            self.assertIn(name, out)
        self.assertNotIn("set -euo", out)

    def test_ports_out_of_range_are_refused(self):
        def config(**env):
            return subprocess.run([shutil.which("bash"), str(SCRIPT), "config"], capture_output=True, text=True,
                                  check=False, env={**os.environ, "HOME": tempfile.gettempdir(), **env})
        for bad in ("0", "65536", "99999999999999999999", "x"):
            r = config(BEAM_ATV_API_PORT=bad)
            self.assertNotEqual(r.returncode, 0, bad)
            self.assertEqual(r.stdout, "", bad)
        r = config(BEAM_ATV_API_PORT="09000", BEAM_ATV_PAIR_PORT="6467")
        self.assertEqual(r.stdout.strip(), 'BEAM_TV_emulator="androidtv 127.0.0.1 api_port=9000"')

    def test_the_two_ports_must_differ(self):
        def config(**env):
            return subprocess.run([shutil.which("bash"), str(SCRIPT), "config"], capture_output=True, text=True,
                                  check=False, env={**os.environ, "HOME": tempfile.gettempdir(), **env})
        r = config(BEAM_ATV_API_PORT="9000", BEAM_ATV_PAIR_PORT="09000")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("must differ", r.stderr)
        r = config(BEAM_ATV_API_PORT="9000", BEAM_ATV_PAIR_PORT="9001")
        self.assertIn("api_port=9000 pair_port=9001", r.stdout)


CATALOGUE = """<sdk:sdk-repository xmlns:sdk="http://schemas.android.com/sdk/android/repo/repository2/03">
<remotePackage path="emulator"><revision><major>1</major></revision><archives><archive><complete>
<size>4</size><checksum>{sha}</checksum><url>emulator.zip</url></complete></archive></archives></remotePackage>
<remotePackage path="platform-tools"><revision><major>1</major></revision><archives><archive><complete>
<size>4</size><checksum>{sha}</checksum><url>platform-tools.zip</url></complete></archive></archives></remotePackage>
</sdk:sdk-repository>"""


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class ToolsTests(unittest.TestCase):
    def test_an_unzip_cut_short_leaves_no_tool_behind(self):
        # unzip on a full disk exits 50 with a truncated, executable adb in place
        import hashlib
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        bin_, cache = pathlib.Path(d, "bin"), pathlib.Path(d, "cache")
        bin_.mkdir()
        pathlib.Path(d, "catalogue.xml").write_text(CATALOGUE.format(sha=hashlib.sha1(b"zip\n").hexdigest()))
        stubs = {
            "curl": f'for a; do [ "$prev" = -o ] && {{ echo zip >"$a"; exit 0; }}; prev=$a; done; cat {d}/catalogue.xml',
            "unzip": 'case "$3" in *platform-tools*) mkdir -p "$5/platform-tools"; echo trunc >"$5/platform-tools/adb";'
                     ' chmod +x "$5/platform-tools/adb"; exit 50 ;;'
                     ' *) mkdir -p "$5/emulator"; printf "#!/bin/sh\\n" >"$5/emulator/emulator";'
                     ' chmod +x "$5/emulator/emulator" ;; esac',
        }
        for name, body in stubs.items():
            (bin_ / name).write_text(f"#!{shutil.which('bash')}\n{body}\n")
            (bin_ / name).chmod(0o755)
        r = subprocess.run([shutil.which("bash"), str(SCRIPT), "setup"], capture_output=True, text=True, check=False,
                           timeout=60, env={**os.environ, "PATH": f"{bin_}:{os.environ['PATH']}", "HOME": d,
                                            "BEAM_ATV_CACHE": str(cache), "BEAM_ATV_NO_NIX": "1"})
        self.assertNotEqual(r.returncode, 0)
        self.assertTrue((cache / "sdk/emulator/emulator").exists(), r.stderr)
        self.assertFalse((cache / "sdk/platform-tools/adb").exists(), r.stderr)


FAKE_ADB = r"""
[ "$1" = -s ] && echo "$2 ${*:3}" >>"$0.calls" && shift 2
case "$*" in
  get-state)  # no device on the first ask, so start looks at the emulator's pid at least once
    [ -n "$NO_DEVICE" ] && exit 1
    [ -f "$0.asked" ] && echo device && exit 0
    touch "$0.asked"; exit 1 ;;
  "shell getprop sys.boot_completed") echo 1 ;;
  "shell dumpsys package "*) echo "    versionName=1.0" ;;
  "shell pm path android") echo "package:/system/framework/framework-res.apk" ;;
  "shell pm path com.google.android.tv.remote.service")  # REMOTE_LATE: still being scanned at first
    [ -n "$REMOTE_LATE" ] && [ ! -f "$0.scanned" ] && touch "$0.scanned" && exit 0
    echo "package:/product/priv-app/AtvRemoteService/AtvRemoteService.apk" ;;
  "shell pm path com.android.vending")  # VENDING_STALE: its self-update never comes
    if [ -n "$VENDING_STALE" ]; then echo "package:/product/priv-app/Phonesky/Phonesky.apk"
    else echo "package:/data/app/~~x==/com.android.vending-y==/base.apk"; fi ;;
  *"resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME")
    printf 'priority=2 preferredOrder=0\ncom.google.android.apps.tv.launcherx/.home.HomeActivity\n' ;;
  "shell dumpsys activity activities")  # SETTINGS_IN_FRONT: an app left open, not the home screen
    [ -n "$SETTINGS_IN_FRONT" ] && echo "  ResumedActivity: ActivityRecord{1 u0 com.android.tv.settings/.MainSettings t9}" && exit 0
    echo "  ResumedActivity: ActivityRecord{1 u0 com.google.android.apps.tv.launcherx/.home.HomeActivity t11}" ;;
  *"resolve-activity --brief -a android.intent.action.VIEW -d 'market://details"*)
    echo "com.android.vending/com.google.android.finsky.Deep" ;;
  "shell cat /proc/net/tcp /proc/net/tcp6") printf '  0: 00000000:1942 00000000:0000 0A\n  1: 00000000:1943 00000000:0000 0A\n' ;;
  "emu redir add"*) echo OK ;;
  "exec-out cat "*) echo '<node text="AB12CD" />' ;;
esac
exit 0
"""


def make_stand_in(path, sleep=None):
    """A native program at `path` whose process name is the file's, as the real emulator's is, and
    the arguments that make it wait N seconds. A shebang script won't do: macOS's ps names a script
    by its interpreter (bash), where Linux's names it by the script. `sleep` under another name is
    the first choice, but a multi-call coreutils (Nix's single-binary build, busybox, uutils) picks
    the program from its own name and refuses one it doesn't know; then Python stands in (Linux
    only: on macOS a framework Python runs under its own name)."""
    sleep = sleep or shutil.which("sleep")
    if sleep:
        os.symlink(sleep, path)
        if subprocess.run([str(path), "0"], capture_output=True, check=False).returncode == 0:
            return "{}"
        os.unlink(path)
    os.symlink(sys.executable, path)
    return "-c 'import time; time.sleep({})'"


@unittest.skipUnless(shutil.which("bash") and shutil.which("ps"), "needs bash and ps (Nix's build sandbox has no ps)")
class StartTests(unittest.TestCase):
    """`start` with a stand-in emulator and adb: nothing boots, nothing listens."""

    def start(self, emulator, command=("start", "--headless"), sleep=None, **env):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        cache = pathlib.Path(d, "cache")

        def tool(path, body):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(f"#!{shutil.which('bash')}\n{body}\n")
            path.chmod(0o755)
        stand_in = cache / "sdk/emulator/emulator-stand-in"
        stand_in.parent.mkdir(parents=True)
        wait = make_stand_in(stand_in, sleep)  # a native program whose name says emulator, like the real one
        tool(cache / "sdk/emulator/emulator", emulator.replace("STAND_IN", f'"${{0%/*}}/emulator-stand-in" {wait.format(600)}'))
        tool(cache / "sdk/platform-tools/adb", FAKE_ADB)
        image = cache / "sdk/system-images/android-36/google-tv/x86"
        image.mkdir(parents=True)
        (image / "system.img").write_text("")
        # not Linux, so no /dev/kvm is needed
        tool(pathlib.Path(d, "bin/uname"), '[ "$1" = -m ] && echo x86_64 || echo Darwin')
        env = {**os.environ, "PATH": f"{d}/bin:{os.environ['PATH']}", "HOME": d, "BEAM_ATV_CACHE": str(cache),
               "BEAM_ATV_MEMORY": "1", "BEAM_ATV_ABI": "x86", "BEAM_ATV_API_LEVEL": "36",
               "BEAM_ATV_TAG": "google-tv", **env}
        for name in ("BEAM_ATV_CONSOLE_PORT", "BEAM_ATV_API_PORT", "BEAM_ATV_PAIR_PORT"):
            if name not in env or env[name] is None:
                env.pop(name, None)
        self.env = env
        r = self.run_script(*command)
        pidfile = cache / "emulator.pid"
        pid = (pidfile.read_text().split() or [""])[0] if pidfile.exists() else ""
        if pid.isdigit():
            self.addCleanup(self.stop_sleep, pid)
        return r

    def run_script(self, *args, **env):
        return subprocess.run([shutil.which("bash"), str(SCRIPT), *args], capture_output=True, text=True,
                              check=False, timeout=60, env={**self.env, **env})

    def adb_calls(self):
        calls = pathlib.Path(self.env["BEAM_ATV_CACHE"], "sdk/platform-tools/adb.calls")
        return calls.read_text().splitlines() if calls.exists() else []

    @staticmethod
    def stop_sleep(pid):
        """End the stand-in emulator: only while that pid is still the stand-in, not a reused one."""
        comm = subprocess.run(["ps", "-p", pid, "-o", "comm="], capture_output=True, text=True, check=False)
        # Linux's ps gives the name (at most 15 characters), macOS's the path it was started by
        if os.path.basename(comm.stdout.strip()) in ("sleep", "emulator", "emulator-stand-in", "emulator-stand-", "python3"):
            subprocess.run(["kill", "-9", pid], capture_output=True, check=False)

    def test_the_one_it_started_counts_whatever_ps_calls_it(self):
        # CI: ps named the new pid something else for a moment, and start said the emulator had exited
        r = self.start("exec sleep 60")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("ready", r.stderr)

    def test_a_boot_timeout_with_a_leading_zero_is_decimal(self):
        r = self.start("exec sleep 60", BEAM_ATV_BOOT_TIMEOUT="0900")
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_it_waits_for_the_package_manager_to_find_the_remote_service(self):
        # CI: just after the boot, the package manager was still scanning /product, and start
        # said the remote service wasn't installed
        r = self.start("exec sleep 60", REMOTE_LATE="1")
        self.assertEqual(r.returncode, 0, r.stderr)
        asked = [c for c in self.adb_calls() if c.endswith("pm path com.google.android.tv.remote.service")]
        self.assertGreaterEqual(len(asked), 2, self.adb_calls())

    def test_it_waits_for_the_home_screen_and_the_play_store(self):
        r = self.start("exec sleep 60")
        self.assertEqual(r.returncode, 0, r.stderr)
        calls = " | ".join(self.adb_calls())
        self.assertIn("dumpsys activity activities", calls)
        self.assertIn("pm path com.android.vending", calls)
        self.assertNotIn("didn't update itself", r.stderr)

    def test_a_play_store_that_never_updates_doesnt_hold_it_up(self):
        r = self.start("exec sleep 60", VENDING_STALE="1", BEAM_ATV_SETTLE_TIMEOUT="0")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("the Play Store didn't update itself within 0s", r.stderr)
        self.assertIn("ready", r.stderr)

    def test_starting_again_doesnt_wait_for_the_home_screen(self):
        # #104 review: a second start, with Settings left open, waited 5 minutes for the home
        # screen and failed. The boot-only waits are for an emulator this run started.
        r = self.start("exec STAND_IN")
        self.assertEqual(r.returncode, 0, r.stderr)
        before = len(self.adb_calls())
        r = self.run_script("start", "--headless", SETTINGS_IN_FRONT="1", VENDING_STALE="1")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("ready", r.stderr)
        again = " | ".join(self.adb_calls()[before:])
        self.assertNotIn("dumpsys activity activities", again)
        self.assertNotIn("pm path com.android.vending", again)
        self.assertIn("pm path com.google.android.tv.remote.service", again)  # still checked

    def test_pair_code_seconds_with_a_leading_zero(self):
        r = self.start("exec sleep 60", command=("pair-code", "08"))
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "AB12CD"), r.stderr)

    def test_later_commands_use_the_serial_it_was_started_with(self):
        # a stand-in that ps calls an emulator, like the real one, so a later run takes its pid as running
        r = self.start("exec STAND_IN", BEAM_ATV_CONSOLE_PORT="5586")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(self.adb_calls())
        self.assertTrue(all(c.startswith("emulator-5586 ") for c in self.adb_calls()), self.adb_calls())
        r = self.run_script("adb", "get-state", BEAM_ATV_CONSOLE_PORT="5554")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.adb_calls()[-1], "emulator-5586 get-state")

    # Multi-call coreutils are a Linux thing; and on macOS the Python fallback isn't named
    # emulator-stand-in in ps (Homebrew's python3 starts the framework's Python under its own name)
    @unittest.skipUnless(sys.platform.startswith("linux"), "a multi-call sleep is Linux's")
    def test_a_multi_call_sleep_still_makes_a_stand_in(self):
        # The AUR build of 0.6.0 failed where `sleep` was a multi-call coreutils: under the name
        # emulator-stand-in it said "unknown program" and exited, so start saw the emulator exit
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d, True)
        multi = pathlib.Path(d, "sleep")
        multi.write_text(f'#!{shutil.which("bash")}\n'
                         f'case "${{0##*/}}" in sleep) exec {shutil.which("sleep")} "$@" ;; '
                         '*) echo "coreutils: unknown program \'${0##*/}\'" >&2; exit 1 ;; esac\n')
        multi.chmod(0o755)
        r = self.start("exec STAND_IN", BEAM_ATV_CONSOLE_PORT="5586", sleep=str(multi))
        self.assertEqual(r.returncode, 0, r.stderr)
        r = self.run_script("adb", "get-state", BEAM_ATV_CONSOLE_PORT="5554")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.adb_calls()[-1], "emulator-5586 get-state")

    def test_an_emulator_that_exits_is_still_noticed(self):
        r = self.start("exit 1", NO_DEVICE="1")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("the emulator exited while waiting for device", r.stderr)


if __name__ == "__main__":
    unittest.main()
