"""A stand-in for libcec's cec-client, for the HDMI-CEC tests. It never touches a bus.
The tests run it as `cec-client` through a small wrapper (tests/contract/cec_harness.py's BeamHome).

It prints what the real one prints, copied from libcec's src/cec-client/cec-client.cpp
(https://github.com/Pulse-Eight/libcec/blob/master/src/cec-client/cec-client.cpp):
ListDevices() for -l, main()'s autodetect and "opening a connection" lines, "waiting for
input" once open and after a command only when it left part of its line unread (main() and
ProcessConsoleCommand: the command and the arguments it takes are consumed from the line;
not in single-command mode, -s), and each ProcessCommand*'s answer ("power status: %s",
"Audio Status: %02x", "volume up: %2X", ...). An unknown command prints nothing.

It records its arguments and every line it reads in $CEC_STUB_LOG, one JSON object per
line: {"argv": [...], "pid": N} when it starts, {"in": "..."} per command (`q` too, which
the real one answers by closing the adapter, and which may put the bus in standby: no
caller should send it), and {"signal": 2} when it's stopped as Ctrl+C stops it. The TV it
pretends to talk to is set by the environment:
  CEC_STUB_ADAPTERS  com ports found, comma-separated ("" for none); default /dev/ttyACM0
  CEC_STUB_POWER     on | standby | ... | unknown (the TV doesn't answer); default on
  CEC_STUB_AUDIO     the audio status byte in hex; default 7f (no audio system)
  CEC_STUB_SELF      the logical address libcec claims; default 4 (playback device 1)
  CEC_STUB_OPEN      fail: the adapter can't be opened
  CEC_STUB_HANG      open, list (-l), or a command (pow, tx, ...): hang there, as on a stuck bus
  CEC_STUB_VERSION   libcec's version; default 7.1.1. Before 7.1.1 there's no `gas`
  CEC_STUB_VOL_STEP  how far volup and voldown move the audio system's volume; default 2
                     (0: a volume that's stuck)
  CEC_STUB_BUSY_LINES  N: libcec log lines (a busy bus) before each answer; default 0
  CEC_STUB_POWER_AFTER N:STATE: the TV's power is STATE (as CEC_STUB_POWER) once N `pow`
                     have been answered, counted across runs in $CEC_STUB_LOG (the pipe's poll).
                     From then on it overrides what `on` and `standby` set
"""
import json
import os
import signal
import sys
import time

ENV = os.environ
LOG = ENV.get("CEC_STUB_LOG")
ADAPTERS = [a for a in ENV.get("CEC_STUB_ADAPTERS", "/dev/ttyACM0").split(",") if a]
HANG = ENV.get("CEC_STUB_HANG", "")
VERSION = ENV.get("CEC_STUB_VERSION", "7.1.1")
HAS_GAS = tuple(int(x) for x in VERSION.split(".")) >= (7, 1, 1)
# How many words after the command each one reads from its line (its ProcessCommand*)
ARGS = {"tx": 1, "on": 1, "standby": 1, "pow": 1, "name": 1}
VOL_STEP = int(ENV.get("CEC_STUB_VOL_STEP") or 2)
BUSY_LINES = int(ENV.get("CEC_STUB_BUSY_LINES") or 0)
POWER = {"on": "on", "standby": "standby", "unknown": "unknown",
         "to-on": "in transition from standby to on", "to-standby": "in transition from on to standby"}


def log(**kw):
    if LOG:
        with open(LOG, "a") as f:
            f.write(json.dumps(kw) + "\n")


def say(text=""):
    print(text, flush=True)


def busy():
    """What a busy bus has libcec print, at -d 1: errors about other devices' traffic."""
    for n in range(BUSY_LINES):
        say(f"ERROR:   [{1000 + n:16}]\tTV (0): <Report Physical Address> to 0f failed: not acked"
            if n % 2 else "source activated: TV (0)")


def pows_answered():
    """How many `pow` the stand-ins have been sent so far, this one too (from the log)."""
    if not LOG or not os.path.exists(LOG):
        return 0
    with open(LOG) as f:   # a line still being written (no newline yet) isn't counted
        return sum(1 for line in f if line.endswith("\n") and json.loads(line).get("in", "").split(" ")[0] == "pow")


def power_now(power):
    after, _, then = ENV.get("CEC_STUB_POWER_AFTER", "").partition(":")
    if after and pows_answered() > int(after):
        return POWER.get(then, "unknown")
    return power


def hang():
    while True:
        time.sleep(1)


def list_devices():
    say(f"libCEC version: {VERSION}, git revision: libcec-{VERSION}, compiled on Tue Jan 01 2024 by builder, "
        "features: P8_USB, DRM, P8_detect, randr, Linux")
    if not ADAPTERS:
        return say("Found devices: NONE")
    say(f"Found devices: {len(ADAPTERS)}\n")
    for n, port in enumerate(ADAPTERS, 1):
        say(f"device:              {n}")
        say(f"com port:            {port}")
        if port.startswith("/dev/tty"):
            say("vendor id:           2548")
            say("product id:          1002")
            say("firmware version:    12")
            say("firmware build date: Tue Feb 14 11:14:05 2017 +0000")
            say("type:                Pulse-Eight USB-CEC Adapter")
        else:
            say("vendor id:           0000")
            say("product id:          0000")
            say("firmware version:    0")
            say("type:                Linux")
        say()


def main(argv):
    def stop(*_):
        log(signal=2)
        say("signal caught: 2 - exiting")
        sys.exit(0)
    signal.signal(signal.SIGINT, stop)
    log(argv=argv, pid=os.getpid())
    if "-l" in argv:
        if HANG == "list":
            hang()
        list_devices()
        return 0
    single = "-s" in argv
    port = argv[-1] if argv and not argv[-1].startswith("-") and argv[-2:-1] != ["-o"] and argv[-2:-1] != ["-t"] \
        and argv[-2:-1] != ["-d"] else ""
    state = {"power": POWER.get(ENV.get("CEC_STUB_POWER", "on"), "unknown"),
             "audio": int(ENV.get("CEC_STUB_AUDIO", "7f"), 16), "self": int(ENV.get("CEC_STUB_SELF", "4"))}
    if not single:
        say("log level set to 1")
        say("== using device type 'playback device'")
        say(f"CEC Parser created - libCEC version {VERSION}")
    if not port:
        if not single:
            print("no serial port given. trying autodetect: ", end="", flush=True)
        if not ADAPTERS:
            say(("autodetect " if single else "") + "FAILED")
            return 1
        if not single:
            say(f"\n path:     /sys/devices/pci0000:00/0000:00:14.0/usb1/1-2\n com port: {ADAPTERS[0]}\n")
        port = ADAPTERS[0]
    say("opening a connection to the CEC adapter...")
    if ENV.get("CEC_STUB_OPEN") == "fail":
        say("ERROR:   [             501]\tcould not open a connection (try 1)")
        say(f"unable to open the device on port {port}")
        return 1
    if HANG == "open":
        hang()
    if not single:
        say("waiting for input")
    for line in sys.stdin:
        line = line.rstrip("\n")
        log(**{"in": line})
        cmd, _, rest = line.partition(" ")
        if cmd and cmd == HANG:
            hang()
        if cmd == "q":   # the real one closes the connection and exits
            return 0
        busy()
        audio = state["audio"]
        if cmd == "pow":
            state["power"] = power_now(state["power"])
            say(f"power status: {state['power']}")
        elif cmd == "name":
            say(f"OSD name of device {int(rest or '0', 16)} is 'TV'")
        elif cmd == "gas" and HAS_GAS:
            say(f"Audio Status: {audio:02x}")
        elif cmd in ("volup", "voldown"):
            if audio != 0x7F:
                vol = max(0, min(100, (audio & 0x7F) + (VOL_STEP if cmd == "volup" else -VOL_STEP)))
                state["audio"] = audio = (audio & 0x80) | vol
            say(f"volume {'up' if cmd == 'volup' else 'down'}: {audio:2X}")
        elif cmd == "mute":
            if audio != 0x7F:
                state["audio"] = audio = audio ^ 0x80
            say(f"mute: {audio:2X}")
        elif cmd == "self":
            say(f"Addresses controlled by libCEC: {state['self']}")
        elif cmd == "on":
            state["power"] = "on"
        elif cmd == "standby":
            state["power"] = "standby"
        if single:
            return 0
        if len(line.split()) > 1 + ARGS.get(cmd, 0):
            say("waiting for input")
    # the real one spins on an empty stdin until a signal stops it
    hang()


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
