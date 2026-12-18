"""Resolve the native Go simulators used by the remaining Python test harnesses."""

import atexit
import os
import pathlib
import shutil
import subprocess
import tempfile
import threading

ROOT = pathlib.Path(__file__).resolve().parents[2]
SIMULATORS = frozenset((
    "atv-sim", "cast-sim", "heos-sim", "lg-sim", "musiccast-sim", "roku-sim", "samsung-sim", "sonos-sim",
))
# The supported hosts are Linux and macOS. A script or text file in the
# staging directory is a broken fixture; a simulator's actual readiness
# handshake verifies its identity and that it can run on this machine.
NATIVE_MAGIC = frozenset((
    b"\x7fELF", b"\xfe\xed\xfa\xce", b"\xce\xfa\xed\xfe", b"\xfe\xed\xfa\xcf", b"\xcf\xfa\xed\xfe",
    b"\xca\xfe\xba\xbe", b"\xbe\xba\xfe\xca", b"\xca\xfe\xba\xbf", b"\xbf\xba\xfe\xca",
))
_build_lock = threading.Lock()
_build_dir = None


class SimBinaryError(RuntimeError):
    def __init__(self, message, *, explicit=False):
        super().__init__(message)
        self.explicit = explicit


def _executable(path, *, explicit):
    try:
        path = path.resolve(strict=True)
        if not path.is_file() or not os.access(path, os.X_OK):
            raise OSError("expected an executable file")
        with path.open("rb") as f:
            if f.read(4) not in NATIVE_MAGIC:
                raise OSError("expected a native executable")
    except (OSError, RuntimeError) as err:
        source = "BEAM_SIM_DIR" if explicit else "Go simulator build"
        raise SimBinaryError(f"{source}: invalid simulator {path}: {err}", explicit=explicit) from err
    return str(path)


def sim_binary(name):
    """Return the absolute path of a staged simulator or an offline, cached build.

    The caller owns the simulator process. An explicit staging directory is
    authoritative and its errors always propagate, even outside strict runs.
    The fallback build directory is private to this Python test process.
    """
    global _build_dir
    if name not in SIMULATORS:
        raise SimBinaryError(f"unknown simulator command: {name!r}", explicit=True)
    supplied = os.environ.get("BEAM_SIM_DIR")
    if supplied:
        return _executable(pathlib.Path(supplied) / name, explicit=True)
    with _build_lock:
        if _build_dir is not None:
            out = _build_dir / name
            if out.exists():
                return _executable(out, explicit=False)
        go = shutil.which("go")
        if not go:
            raise SimBinaryError(f"{name} needs Go or BEAM_SIM_DIR=/path/to/simulators")
        if _build_dir is None:
            _build_dir = pathlib.Path(tempfile.mkdtemp(prefix="beam-sim-bin-"))
            atexit.register(shutil.rmtree, _build_dir, ignore_errors=True)
        out = _build_dir / name
        env = {**os.environ, "CGO_ENABLED": "0", "GOPROXY": "off", "GONOPROXY": "none",
               "GOTOOLCHAIN": "local", "GOSUMDB": "off"}
        try:
            subprocess.run([go, "build", "-trimpath", "-o", str(out), f"./cmd/{name}"],
                           cwd=ROOT / "core", env=env, check=True, timeout=600)
            return _executable(out, explicit=False)
        except (OSError, subprocess.SubprocessError, SimBinaryError) as err:
            out.unlink(missing_ok=True)
            raise SimBinaryError(f"could not build {name} offline: {err}") from err
