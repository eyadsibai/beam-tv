"""What the contract tests share: which implementation runs, and a scratch home for it.

The contract tests run a tool as a subprocess, the way beam, cast, the plugin and the Mac
app do, and check only what those callers see: stdout and stderr byte for byte, the exit
code, and what a stub on 127.0.0.1 received. They don't care which language answers, so
the same suite runs against each implementation:

  BEAM_IMPL=python (the default)  the Python tools in .local/share/beam
  BEAM_IMPL=go                    beam-core: $BEAM_CORE if set, else built here with `go build`

  BEAM_IMPL=go python3 -B -m unittest discover -s tests/contract -v

The dlna tests skip when 127.0.0.1:1900 is taken; BEAM_CONTRACT_STRICT=1 (CI) fails instead.
"""
import atexit
import os
import pathlib
import shutil
import socket
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
SHARE = ROOT / ".local" / "share" / "beam"
IMPL = os.environ.get("BEAM_IMPL", "python")
if IMPL not in ("python", "go"):
    raise SystemExit(f"BEAM_IMPL must be python or go, not {IMPL!r}")

_core = None


def core():
    """The beam-core binary to test: $BEAM_CORE, or one built from core/ into a temp folder."""
    global _core
    if _core:
        return _core
    if os.environ.get("BEAM_CORE"):
        _core = os.path.abspath(os.environ["BEAM_CORE"])  # linked from a scratch home: never relative
        return _core
    go = shutil.which("go")
    if not go:
        raise unittest.SkipTest("BEAM_IMPL=go needs Go (or BEAM_CORE=path/to/beam-core)")
    tmp = tempfile.mkdtemp(prefix="beam-core-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    out = pathlib.Path(tmp) / "beam-core"
    subprocess.run([go, "build", "-o", str(out), "./cmd/beam-core"], cwd=ROOT / "core", check=True,
                   timeout=600)
    _core = str(out)
    return _core


class Home:
    """A scratch HOME with its own config and state folders, and the command lines to run
    each tool in it. The real ~/.config/beam is never read."""

    def __init__(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-contract-")
        self.root = pathlib.Path(self.tmp.name)
        self.config = self.root / "config" / "beam" / "config"
        self.config.parent.mkdir(parents=True)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        keep = ("PATH", "LANG", "LC_ALL", "TMPDIR", "SYSTEMROOT")
        self.env = {k: v for k, v in os.environ.items() if k in keep}
        self.env.update(HOME=str(self.root), XDG_CONFIG_HOME=str(self.root / "config"),
                        XDG_STATE_HOME=str(self.root / "state"), XDG_DATA_HOME=str(self.root / "share"),
                        XDG_CACHE_HOME=str(self.root / "cache"), PYTHONDONTWRITEBYTECODE="1",
                        BEAM_NO_DISCOVERY="1")   # no tool looks for a TV on the LAN (CONTRIBUTING.md)

    def cleanup(self):
        self.tmp.cleanup()

    def argv(self, tool):
        """The command line that runs `tool` (dlna or tvcommon) in this implementation."""
        if IMPL == "go":
            link = self.bin / tool
            if not link.exists():
                link.symlink_to(core())   # beam-core picks the tool from its name, as installed
            return [str(link)]
        script = SHARE / f"{tool}.py"
        if not script.exists():          # before the move to .local/share/beam
            script = ROOT / ".local" / "bin" / tool
        return [sys.executable, str(script)]

    def run(self, tool, *args, env=None, timeout=60, **kw):
        return subprocess.run(self.argv(tool) + [str(a) for a in args], capture_output=True,
                              env={**self.env, **(env or {})}, timeout=timeout, cwd=self.root,
                              check=False, **kw)

    def popen(self, tool, *args, env=None, **kw):
        return subprocess.Popen(self.argv(tool) + [str(a) for a in args],
                                env={**self.env, **(env or {})}, cwd=self.root, **kw)


def free_port():
    """A port free for both TCP and UDP on 127.0.0.1 (dlna uses one number for both)."""
    for _ in range(50):
        with socket.socket() as t:
            t.bind(("127.0.0.1", 0))
            port = t.getsockname()[1]
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as u:
                try:
                    u.bind(("", port))
                except OSError:
                    continue
            return port
    raise RuntimeError("no free port")
