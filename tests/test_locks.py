"""Every uv script (a file with a PEP 723 `# /// script` header) has its lock beside it
(`uv lock --script FILE` writes FILE.lock), and the lock was made from the header as it is
now. uv runs a script with the versions in its lock, so these are the versions CI tested.

This checks offline that each lock matches its header; CI also runs `uv lock --script FILE
--check` against PyPI. After changing a header, run `uv lock --script FILE` again."""
import os
import pathlib
import re
import subprocess
import tomllib
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]


def uv_scripts():
    """The repo's files with a PEP 723 script header (what git tracks, else all under .local)."""
    try:
        files = subprocess.run(["git", "-C", str(ROOT), "ls-files", "-z", "--", ".local"], capture_output=True,
                               check=True, timeout=30).stdout.decode().split("\0")
        paths = [ROOT / f for f in files if f]
    except (OSError, subprocess.SubprocessError):
        paths = []
    if not paths:  # not a checkout, e.g. a source tarball or the Nix build
        paths = [p for p in (ROOT / ".local").rglob("*") if "__pycache__" not in p.parts]
    out = []
    for p in sorted(paths):
        if p.suffix == ".lock" or not p.is_file():
            continue
        try:
            text = p.read_text()
        except UnicodeDecodeError:
            continue
        if re.search(r"(?m)^# /// script$", text):
            out.append(p)
    return out


def header(path):
    """The script's PEP 723 metadata, as a dict."""
    m = re.search(r"(?ms)^# /// script\s*$(.*?)^# ///\s*$", path.read_text())
    return tomllib.loads("\n".join(line[2:] if line.startswith("# ") else line[1:] for line in m[1].splitlines()))


def norm_name(name):
    return re.sub(r"[-_.]+", "-", name).lower()


def requirement(req):
    """'websockets>=13,<18' -> ('websockets', {'>=13', '<18'})."""
    m = re.fullmatch(r"\s*([A-Za-z0-9][A-Za-z0-9._-]*)\s*(.*?)\s*", req)
    return norm_name(m[1]), {s.replace(" ", "") for s in m[2].split(",") if s.strip()}


class ScriptLocks(unittest.TestCase):
    def test_the_scripts_are_found(self):
        # None now: the media keys (mpris.py, the last) are in Go. A new one needs its lock
        self.assertEqual({p.name for p in uv_scripts()}, set())

    def test_each_script_has_a_lock_made_from_its_header(self):
        for script in uv_scripts():
            with self.subTest(script=script.name):
                lock_path = script.with_name(script.name + ".lock")
                self.assertTrue(lock_path.is_file(), f"no lock: run uv lock --script {script.relative_to(ROOT)}")
                lock = tomllib.loads(lock_path.read_text())
                meta = header(script)
                stale = f"{lock_path.name} is out of date: run uv lock --script {script.relative_to(ROOT)}"
                self.assertEqual(lock.get("requires-python"), meta.get("requires-python"), stale)
                want = dict(requirement(r) for r in meta.get("dependencies", []))
                got = {norm_name(r["name"]): {s.replace(" ", "") for s in r.get("specifier", "").split(",") if s}
                       for r in lock.get("manifest", {}).get("requirements", [])}
                self.assertEqual(got, want, stale)
                locked = {norm_name(p["name"]) for p in lock.get("package", [])}
                self.assertTrue(set(want) <= locked, stale)

    def test_each_dependency_has_an_upper_bound(self):
        # The lock pins what runs; the bound keeps a re-lock from jumping a major version
        for script in uv_scripts():
            for req in header(script).get("dependencies", []):
                with self.subTest(script=script.name, req=req):
                    self.assertTrue(any(s.startswith("<") for s in requirement(req)[1]), req)


if __name__ == "__main__":
    unittest.main()
