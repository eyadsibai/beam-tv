"""A stand-in for Android's adb, and the Android TV it talks to, for the Python suites that
run beam on an Android TV (through tests/contract/androidtv_harness.py). The Go contract
tests have it in Go, core/internal/contract/adb, which writes and answers the same byte for
byte (TestADB_SameAsThePythonStub, in core/internal/contract/androidtv). It never starts an adb server
and never touches a device or the network.

The tests run it as `adb`, through a small wrapper. It records each run's arguments in
$ADB_STUB/log, one JSON list a line: what a Beam calls adb with is part of its contract.
And in $ADB_STUB/env, one line a run: ADB_MDNS as it was given ("-" when unset).

What it answers comes from files in $ADB_STUB (each optional):
  devstate      "", device, unauthorized, offline, gone; "offline>device": offline once, then device
  serial        the serial `adb devices` lists (default 192.0.2.31:5555); connect sets it
  connect       what `adb connect` says (default "connected to <serial>")
  after_connect the devstate a connect leaves (default device)
  mdns          the lines of `adb mdns services`
  hang          present: every call hangs 30 s
  slow          seconds each call into the TV (-s ...) takes first
  dump          `cat /proc/uptime; dumpsys media_session`'s output, as is
  position, player_state, title, step, dump_head
                a tiny player instead: fast-forward and rewind move its position by step s
  dispatch_err  `cmd media_session dispatch` says this on stderr (Android 9), status 0
  components    `cmd package query-activities ...`'s output
  packages      `pm list packages -3`'s output
  am_start_err  what `am start` says on stderr (status 0, as am does)
  monkey        what monkey says (default "Events injected: 1")
  installed     present: `pm path` finds the package
  screen.png    what `exec-out screencap -p` sends
"""
import json
import os
import pathlib
import sys
import time

d = pathlib.Path(os.environ["ADB_STUB"])
args = sys.argv[1:]
with open(d / "log", "a") as f:
    f.write(json.dumps(args) + "\n")
with open(d / "env", "a") as f:
    f.write(f"ADB_MDNS={os.environ.get('ADB_MDNS', '-')}\n")


def read(name, default=""):
    p = d / name
    return p.read_text() if p.exists() else default


if (d / "hang").exists():
    time.sleep(30)
state = read("devstate").strip()            # "", device, unauthorized, offline
serial = read("serial", "192.0.2.31:5555").strip()
if args == ["devices"]:
    if ">" in state:                    # "offline>device": offline this once, then device
        state, rest = state.split(">", 1)
        (d / "devstate").write_text(rest)
    print("List of devices attached")
    if state:
        print(f"{serial}\t{state}")
    sys.exit(0)
if args[:1] == ["connect"]:
    msg = read("connect", f"connected to {args[1]}")
    print(msg.strip())
    if msg.startswith("connected"):
        (d / "devstate").write_text(read("after_connect", "device"))
        (d / "serial").write_text(args[1])
    sys.exit(0)                         # adb exits 0 even when connect fails
if args[:1] == ["pair"]:
    print("Successfully paired to " + args[1] + " [guid=adb-ABC]" if args[2] == "123456"
          else "Failed: Wrong password or connection was dropped.")
    sys.exit(0)
if args[:2] == ["mdns", "services"]:
    print("List of discovered mdns services")
    print(read("mdns").rstrip())
    sys.exit(0)
if args[:1] == ["disconnect"]:
    sys.exit(0)
if args[:1] == ["-s"]:
    if read("slow"):
        time.sleep(float(read("slow")))
    if state != "device":
        sys.stderr.write({"unauthorized": "error: device unauthorized.\n", "offline": "error: device offline\n",
                          "gone": "adb: error: failed to get feature set: device offline\n"}
                         .get(state, f"error: device '{args[1]}' not found\n"))
        sys.exit(1)
    kind, cmd = args[2], args[3]
    if kind == "exec-out" and cmd == "screencap -p":
        sys.stdout.buffer.write((d / "screen.png").read_bytes())
        sys.exit(0)
    if cmd == "cat /proc/uptime; dumpsys media_session":
        pos = read("position")
        if pos:
            step_state = read("player_state", "PAUSED(2)").strip()
            print("81725.45 160532.10")
            print(read("dump_head"), end="")
            print("      active=true")
            print(f"      state=PlaybackState {{state={step_state}, position={int(float(pos) * 1000)}, buffered position=0, "
                  "speed=0.0, updated=81725450, actions=3669, custom actions=[], active item id=-1, error=null}")
            print(f"      metadata: size=3, description={read('title', 'A Film')}, null, null")
        else:
            print(read("dump"), end="")
        sys.exit(0)
    if cmd.startswith("cmd media_session dispatch "):
        if read("dispatch_err"):         # Android 9: no such command, said on stderr, status 0
            sys.stderr.write(read("dispatch_err"))
            sys.exit(0)
        key = cmd.rsplit(" ", 1)[1]
        step = float(read("step", "10"))
        if read("position"):
            p = float(read("position")) + {"fast-forward": step, "rewind": -step}.get(key, 0)
            (d / "position").write_text(str(max(0.0, p)))
        sys.exit(0)
    if cmd.startswith("cmd package query-activities"):
        print(read("components"), end="")
        sys.exit(0)
    if cmd == "pm list packages -3":
        print(read("packages"), end="")
        sys.exit(0)
    if cmd.startswith("am start "):
        sys.stderr.write(read("am_start_err"))
        sys.exit(0)                     # am start exits 0 even when it refuses
    if cmd.startswith("monkey "):
        print(read("monkey", "Events injected: 1"))
        sys.exit(0)
    if cmd.startswith("pm path "):
        if read("installed"):
            print("package:/data/app/com.limelight-1/base.apk")
        sys.exit(0)
    sys.exit(0)
sys.exit(0)
