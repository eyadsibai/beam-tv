"""A stand-in Linux desktop for the wireless screen's contract tests (tests/contract/
screen_harness.py): Hyprland (hyprctl), the systemd user session (systemctl, systemd-run),
Sunshine, PipeWire (pactl), ss and xdg-open, one small pretend machine between them.

    python3 desktop.py <program> <its arguments>

Its state is $SCREEN_DESKTOP/state.json, which a test reads and changes (STATE below says
what's in it); each run holds a lock on it. $SCREEN_DESKTOP/acts has a JSON line for each run
that changed something, in order, and /runs one for every run: a test pins what was done to
the desktop, not how often it was asked. It never runs another program or opens a socket.
What the real ones say on stderr, these do too: beam screen keeps it, or not, on purpose.

"hang": [<the start of a command line>, "before" or "after", seconds] makes the next run that
matches wait there, before doing its part or after, so a test can kill what's going on then
($SCREEN_DESKTOP/hanging appears as it starts to wait).
"""
import fcntl
import json
import os
import pathlib
import re
import signal
import sys
import time

STATE = {
    # Hyprland
    "instances": ["sim-1"],      # the HYPRLAND_INSTANCE_SIGNATUREs that answer
    "monitors": [{"name": "eDP-1", "width": 2560, "height": 1600, "refreshRate": 165.0, "x": 0, "y": 0,
                  "scale": 1.6, "focused": True, "rule": None}],
    "lua": False,                # run from a Lua config: hyprctl keyword does nothing, eval does
    "create": "TV",              # what `output create headless TV` makes ("HEADLESS-2": an older Hyprland; "": nothing)
    "create_late": 0,            # it's there only after so many looks
    "instance": None,            # the instance the last hyprctl (but `version`) spoke to
    "refuse_rules": False,       # a monitor rule is an error
    "profile": [0, "1920x1080"],  # a monitor daemon sets this size again after the next N rules
    # The systemd user session: name: active. Units not here don't exist
    "units": {},
    "start_fails": [],           # units that won't start
    "lingers": 0,                # tv-sunshine is still loaded for so many looks after it stops
    "run_fails": False,          # systemd-run can't start anything (a number: so many times)
    "dies": [],                  # what the next runs of it do as they start: "" (nothing), "gone" (it ends, and systemd
                                 # has given it up) or "restarting" (it ends, and systemd starts it again and again)
    # Sunshine
    "listening": True,           # its port answers once it runs
    "run": None,                 # the conf it was last started with, its text then, and the options
    # PipeWire
    "pactl": True,               # the server answers
    "sinks": ["alsa_output.speakers"],
    "default_sink": "alsa_output.speakers",
    "streams": {"41": "alsa_output.speakers"},   # what plays: id: sink
    "modules": {},               # null sinks: id: sink name
    "wayland": None,             # the WAYLAND_DISPLAY the browser was opened with
    "hang": None,
}
UNIT = "tv-sunshine.service"
# What systemd-run says on stderr, when it worked and when it didn't
RUNNING = f"Running as unit: {UNIT}; invocation ID: 3f2a6c1e9b7d4e0fa1c2d3e4f5a6b7c8"
RUN_FAILED = f"Failed to start transient service unit: Unit {UNIT} was already loaded or has a fragment file."


class Desktop:
    def __init__(self, folder):
        self.dir = pathlib.Path(folder)
        with open(self.dir / "state.json", encoding="utf-8") as f:
            self.st = json.load(f)
        self.acted = False

    def save(self):
        tmp = self.dir / "state.tmp"
        tmp.write_text(json.dumps(self.st), encoding="utf-8")
        tmp.replace(self.dir / "state.json")

    def note(self, log, argv):
        with open(self.dir / log, "a", encoding="utf-8") as f:
            f.write(json.dumps(argv) + "\n")

    # ---------- hyprctl ----------

    def hyprctl(self, args):
        if os.environ.get("HYPRLAND_INSTANCE_SIGNATURE") not in self.st["instances"]:
            return 1, "HYPRLAND_INSTANCE_SIGNATURE not set! (is hyprland running?)"
        js = "-j" in args
        args = [a for a in args if a != "-j"]
        mons = self.st["monitors"]
        if args == ["version"]:
            return 0, "Hyprland, a stand-in"
        self.st["instance"] = os.environ["HYPRLAND_INSTANCE_SIGNATURE"]
        if args in (["monitors"], ["monitors", "all"]):
            for m in [m for m in mons if m.get("late")]:
                m["late"] -= 1
                if not m["late"]:
                    del m["late"]
            shown = [m for m in mons if not m.get("late") and (args[1:] or not m.get("disabled"))]
            return 0, json.dumps(shown) if js else "".join(f"Monitor {m['name']}\n" for m in shown)
        if args[:3] == ["output", "create", "headless"]:
            if self.st["create"]:
                mons.append({"name": self.st["create"], "width": 1920, "height": 1080, "refreshRate": 60.0, "x": 2560,
                             "y": 0, "scale": 1.0, "focused": False, "rule": None,
                             **({"late": self.st["create_late"] + 1} if self.st["create_late"] else {})})
                self.acted = True
            return 0, "ok"
        if args[:2] == ["output", "remove"]:
            left = [m for m in mons if m["name"] != args[2]]
            self.acted = len(left) < len(mons)
            self.st["monitors"] = left
            return 0, "ok" if self.acted else "output not found"
        if args[:2] == ["keyword", "monitor"]:
            if self.st["lua"]:
                return 0, "keyword can't work with non-legacy parsers. Use eval."
            return 0, self.rule(args[2].split(","))
        if args[:1] == ["eval"] and self.st["lua"]:
            m = re.fullmatch(r'hl\.monitor\(\{ output = "(.*?)", mode = "(.*?)", position = "(.*?)", scale = (.*?) \}\)', args[1])
            return 0, self.rule(m.groups()) if m else "error: bad lua"
        return 1, "unknown request"

    def rule(self, words):
        name, mode, pos, scale = words
        for m in self.st["monitors"]:
            if m["name"] == name and not self.st["refuse_rules"]:
                times, size = self.st["profile"]
                if times:
                    self.st["profile"][0] -= 1
                else:
                    size = mode.split("@")[0]
                m["width"], m["height"] = map(int, size.split("x"))
                m["refreshRate"] = float(mode.partition("@")[2] or 60)
                if re.fullmatch(r"-?\d+x-?\d+", pos):
                    m["x"], m["y"] = map(int, pos.split("x"))
                m["scale"] = float(scale) if scale != "auto" else 1.0
                m["rule"] = [mode, pos, scale]
                self.acted = True
                return "ok"
        return "invalid monitor rule"

    # ---------- the systemd user session ----------

    def systemctl(self, args):
        if args[:1] != ["--user"]:
            return 1, "a stand-in: only the user session"
        verb, names = args[1], [a for a in args[2:] if not a.startswith("-") and a != "LoadState"]
        units, name = self.st["units"], names[0]
        if verb == "is-active":
            return (0 if units.get(name) else 3), ""
        if verb == "show":
            if name in units or (name == UNIT and self.st["lingers"]):
                if name not in units and self.st["lingers"] > 0:
                    self.st["lingers"] -= 1
                return 0, "loaded"
            return 0, "not-found"
        if verb == "stop":
            if name not in units:
                return 5, "", f"Failed to stop {name}: Unit {name} not loaded."
            self.acted = units[name]
            if name == UNIT:
                del units[name]      # transient: gone once it stops
            else:
                units[name] = False
            return 0, ""
        if verb == "start":
            if name not in units:
                return 5, "", f"Failed to start {name}: Unit {name} not found."
            if name in self.st["start_fails"]:
                return 1, "", (f"Job for {name} failed because the control process exited with error code.\n"
                               f'See "systemctl --user status {name}" and "journalctl --user -xeu {name}" for details.')
            self.acted = not units[name]
            units[name] = True
            return 0, ""
        if verb == "reset-failed":
            return (0, "") if name in units else (1, "", f"Failed to reset failed state of unit {name}: Unit {name} not loaded.")
        return 1, "", f"Unknown command verb '{verb}'."

    def systemd_run(self, args):
        fails = self.st["run_fails"]
        if fails and fails is not True:
            self.st["run_fails"] = fails - 1
        if fails or UNIT in self.st["units"]:
            return 1, "", RUN_FAILED
        cut = args.index("sunshine")
        conf = args[cut + 1]
        text = pathlib.Path(conf).read_text(encoding="utf-8")
        log = pathlib.Path(re.search(r"^log_path = (.*)$", text, re.M)[1]).resolve()
        if not log.is_relative_to(pathlib.Path(os.environ["HOME"]).resolve()):
            return 1, f"a stand-in: log_path {log} is outside HOME"
        self.st["run"] = {"options": args[:cut], "conf": conf, "text": text}
        dies = self.st["dies"].pop(0) if self.st["dies"] else ""
        if dies != "gone":
            self.st["units"][UNIT] = not dies
        log.write_text("Info: Sunshine, a stand-in\n", encoding="utf-8")   # a new log each run
        self.acted = True
        return 0, "", RUNNING

    def ss(self, args):
        up = self.st["units"].get(UNIT) and self.st["listening"] and args[-1] == "sport = :47989"
        return 0, "LISTEN 0 4096 *:47989 *:*" if up else ""

    # ---------- PipeWire ----------

    def pactl(self, args):
        st = self.st
        if not st["pactl"]:
            return 1, "", "Connection failure: Connection refused\npa_context_connect() failed: Connection refused"
        if args == ["info"]:
            return 0, "Server Name: a stand-in"
        if args == ["get-default-sink"]:
            return 0, st["default_sink"]
        if args[:2] == ["list", "short"]:
            rows = {"sinks": [[str(50 + n), s, "PipeWire"] for n, s in enumerate(st["sinks"])],
                    "sink-inputs": [[i, s, "7"] for i, s in st["streams"].items()],
                    "modules": [["1", "libpipewire-module-rt", ""]]
                    + [[i, "module-null-sink", f"sink_name={s} rate=48000"] for i, s in st["modules"].items()]}[args[2]]
            return 0, "\n".join("\t".join(r) for r in rows)
        if args[0] == "set-default-sink" and args[1] in st["sinks"]:
            self.acted = st["default_sink"] != args[1]
            st["default_sink"] = args[1]
            return 0, ""
        if args[0] == "move-sink-input" and args[1] in st["streams"] and args[2] in st["sinks"]:
            self.acted = st["streams"][args[1]] != args[2]
            st["streams"][args[1]] = args[2]
            return 0, ""
        if args[0] == "unload-module" and args[1] in st["modules"]:
            st["sinks"].remove(st["modules"].pop(args[1]))
            self.acted = True
            return 0, ""
        return 1, "", "Failure: No such entity"

    def xdg_open(self, args):
        self.st["wayland"] = os.environ.get("WAYLAND_DISPLAY")
        self.acted = True
        return 0, ""

    def sunshine(self, args):
        self.acted = True   # only ever run by systemd-run: a run of its own shows in the acts
        return 1, ""


def main(name, args):
    folder = os.environ["SCREEN_DESKTOP"]

    def locked(part):
        with open(os.path.join(folder, "lock"), "w", encoding="utf-8") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            return part(Desktop(folder))

    def hang(when):
        """Seconds to wait here, once: the state forgets it."""
        def part(d):
            h = d.st["hang"]
            if not h or h[1] != when or not " ".join([name, *args]).startswith(h[0]):
                return 0
            d.st["hang"] = None
            d.save()
            (d.dir / "hanging").write_text("")
            return h[2]
        parent, end = os.getppid(), time.monotonic() + locked(part)
        while time.monotonic() < end:
            time.sleep(0.02)
            if os.getppid() != parent:   # what ran it was killed outright: so is this
                os._exit(137)

    def do(d):
        d.note("runs", [name, *args])
        code, out, *err = getattr(d, name.replace("-", "_"))(args)
        d.save()
        if d.acted:
            d.note("acts", [name, *args])
        return code, out, "".join(err)

    hang("before")
    code, out, err = locked(do)
    hang("after")
    if out:
        print(out.rstrip("\n"))
    if err:   # the real ones say why on stderr
        print(err, file=sys.stderr)
    return code


if __name__ == "__main__":
    signal.signal(signal.SIGINT, signal.SIG_DFL)   # a Ctrl-C ends it as it ends the real ones: without a word
    sys.exit(main(sys.argv[1], sys.argv[2:]))
