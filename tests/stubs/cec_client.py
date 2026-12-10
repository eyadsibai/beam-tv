"""A stand-in for libcec's cec-client, for the cectv tests. It never touches a bus.
The tests run it as `cec-client` through a small wrapper (tests/test_cectv.py's Sandbox).

It prints what the real one prints, copied from libcec's src/cec-client/cec-client.cpp
(https://github.com/Pulse-Eight/libcec/blob/master/src/cec-client/cec-client.cpp):
ListDevices() for -l, main()'s autodetect and "opening a connection" lines, "waiting for
input" once open and after a command only when it left part of its line unread (main() and
ProcessConsoleCommand: the command and the arguments it takes are consumed from the line;
not in single-command mode, -s), and each ProcessCommand*'s answer ("power status: %s",
"Audio Status: %02x", "volume up: %2X", ...). An unknown command prints nothing.

It records its arguments and every line it reads in $CEC_STUB_LOG, one JSON object per
line: {"argv": [...]} when it starts, {"in": "..."} per command. The TV it pretends to
talk to is set by the environment:
  CEC_STUB_ADAPTERS  com ports found, comma-separated ("" for none); default /dev/ttyACM0
  CEC_STUB_POWER     on | standby | ... | unknown (the TV doesn't answer); default on
  CEC_STUB_AUDIO     the audio status byte in hex; default 7f (no audio system)
  CEC_STUB_SELF      the logical address libcec claims; default 4 (playback device 1)
  CEC_STUB_OPEN      fail: the adapter can't be opened
  CEC_STUB_HANG      open, or a command (pow, tx, ...): hang there, as on a stuck bus
  CEC_STUB_VERSION   libcec's version; default 7.1.1. Before 7.1.1 there's no `gas`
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
POWER = {"on": "on", "standby": "standby", "unknown": "unknown",
         "to-on": "in transition from standby to on", "to-standby": "in transition from on to standby"}


def log(**kw):
    if LOG:
        with open(LOG, "a") as f:
            f.write(json.dumps(kw) + "\n")


def say(text=""):
    print(text, flush=True)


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
    log(argv=argv)
    if "-l" in argv:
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
    def stop(*_):
        log(signal=2)
        say("signal caught: 2 - exiting")
        sys.exit(0)
    signal.signal(signal.SIGINT, stop)
    if not single:
        say("waiting for input")
    for line in sys.stdin:
        line = line.rstrip("\n")
        log(**{"in": line})
        cmd, _, rest = line.partition(" ")
        if cmd and cmd == HANG:
            hang()
        audio = state["audio"]
        if cmd == "pow":
            say(f"power status: {state['power']}")
        elif cmd == "name":
            say(f"OSD name of device {int(rest or '0', 16)} is 'TV'")
        elif cmd == "gas" and HAS_GAS:
            say(f"Audio Status: {audio:02x}")
        elif cmd in ("volup", "voldown"):
            if audio != 0x7F:
                vol = max(0, min(100, (audio & 0x7F) + (2 if cmd == "volup" else -2)))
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
