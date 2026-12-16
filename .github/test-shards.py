#!/usr/bin/env python3
"""Split a unittest suite into CI shards by test module.

    python3 -B .github/test-shards.py run SUITE SHARD [-v] [--parallel[=N]]   run a shard
    python3 -B .github/test-shards.py list SUITE SHARD                         print its test ids
    python3 -B .github/test-shards.py check                    check every suite's shards (below)

--parallel runs the shard's modules side by side, each in a process of its own, N at a time (the
computer's CPUs when N isn't given), heaviest first, then those in ALONE one at a time with nothing
beside them. Each module's output is printed together when it ends, and a table of them at the
end. A module's verdict is unittest's (a class whose setUpClass skips is one skip); it fails
too when it runs and skips nothing, or ends before unittest says how it went.

SHARD is I/N, shard I of N counted from 1, or job:J/T, a matrix job's strategy.job-index and
strategy.job-total, as CI passes it, so the matrix's real length is what's checked against the
suite's shard count. A shard with no tests fails.

A suite is what `python3 -m unittest discover -s START` finds, loaded the same way; a shard is
the tests of some of its modules, in discovery order. Modules go to shards by their seconds in
a main run (the tables below, from its CI log), heaviest first onto the lightest shard, so the split is
the same on every run. A module that isn't in its table yet (a new test file) still gets a
shard: it counts as UNLISTED seconds, as do the modules that took a second or less. Re-balance
by updating the tables from a main run's log.

check builds every shard of every suite the way run does (numbered both I/N and job:J/T), and fails if their tests together
aren't exactly one discover's (a test in no shard, or in two), if a shard is empty, or if
ci.yml (read as YAML, shell comments left out) doesn't run each suite with its matrix's job
index and total, or runs one under a continue-on-error, or under an if other than the plan job's
(PLANNED: skipped only when .github/ci-plan.sh says so).
"""

import collections
import os
import re
import sys
import unittest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# Seconds per module, by suite, a line each and sorted by name: branches that add or remove
# test modules then rarely conflict here. Linux's are run 49663837248's, modules side by side, 4 at
# a time (the table at the end of a --parallel job's log)
UNIT_LINUX = {
    "contract.test_beam_chromecast": 47,
    "contract.test_beam_discover": 234,
    "contract.test_beam_doctor": 6,
    "contract.test_beam_lg_apps": 1,
    "contract.test_beam_lg_pipe": 1,
    "contract.test_beam_lg_screen": 1,
    "contract.test_beam_lg_youtube": 1,
    "contract.test_beam_library": 48,
    "contract.test_beam_mcp": 8,
    "contract.test_beam_scenes": 10,
    "contract.test_beam_settings": 15,
    "contract.test_beam_settings_go": 1,
    "contract.test_beam_setup": 612,
    "contract.test_beam_speakers": 81,
    "contract.test_beam_status": 32,
    "contract.test_beam_web": 31,
    "contract.test_cast_pipe": 76,
    "contract.test_caster": 267,
    "contract.test_caster_media": 155,
    "contract.test_config": 9,
    "contract.test_dlna": 1,
    "contract.test_harness": 1,
    "contract.test_lg": 1,
    "contract.test_lg_local": 1,
    "contract.test_lg_screen": 1,
    "contract.test_names": 6,
    "contract.test_roku": 1,
    "contract.test_screen": 237,
    "contract.test_screen_setup": 202,
    "contract.test_screen_tv": 408,
    "contract.test_web_send": 1,
    "test_androidtv": 1,
    "test_apps": 1,
    "test_apt_install": 1,
    "test_aur_packages": 1,
    "test_beam": 66,
    "test_broadcast": 69,
    "test_cast_service": 13,
    "test_cast_sim": 1,
    "test_chromecast": 8,
    "test_ci_plan": 5,
    "test_completions": 21,
    "test_distro_check": 1,
    "test_dlna_wrapper": 1,
    "test_emulator_script": 28,
    "test_extension": 1,
    "test_heos_sim": 1,
    "test_library": 5,
    "test_links": 6,
    "test_locks": 1,
    "test_log": 30,
    "test_no_discovery": 3,
    "test_plugin": 1,
    "test_roku_sim": 2,
    "test_skill": 1,
    "test_speaker": 1,
    "test_stdin": 21,
    "test_tv_emulator": 7,
    "test_web": 1,
}
# macOS's are medians of the runs 49118506740, 49118571661, 49119684366 and 49122516858
# (test_cast_pipe against beam-core: 49119684366 only, the one that ran it). test_caster and
# test_caster_media are estimates, from Linux's: no macOS run has finished with them yet
UNIT_MACOS = {
    "contract.test_beam_doctor": 20,
    "contract.test_beam_library": 60,
    "contract.test_beam_settings": 42,
    "contract.test_beam_speakers": 73,
    "contract.test_beam_web": 40,
    "contract.test_caster": 300,
    "contract.test_caster_media": 230,
    "contract.test_config": 28,
    "contract.test_lg_screen": 18,
    "contract.test_names": 38,
    "contract.test_screen": 36,
    "contract.test_screen_setup": 2,
    "contract.test_screen_tv": 2,
    "contract.test_web_send": 2,
    "test_androidtv": 3,
    "test_apps": 4,
    "test_beam": 78,
    "test_broadcast": 80,
    "test_cast_service": 6,
    "test_chromecast": 9,
    "test_ci_plan": 8,
    "test_completions": 43,
    "test_emulator_script": 30,
    "test_library": 7,
    "test_links": 14,
    "test_log": 407,
    "test_roku_sim": 3,
    "test_speaker": 7,
    "test_stdin": 23,
}
# The contract suite against beam-core on Linux, run --parallel: seconds a module, from the table
# at the end of a run's log
CONTRACT_GO_LINUX = {
    "test_beam_chromecast": 27,
    "test_beam_discover": 198,
    "test_beam_doctor": 5,
    "test_beam_lg_apps": 40,
    "test_beam_lg_pipe": 19,
    "test_beam_lg_screen": 34,
    "test_beam_lg_youtube": 60,
    "test_beam_library": 34,
    "test_beam_mcp": 7,
    "test_beam_scenes": 1,
    "test_beam_settings": 5,
    "test_beam_settings_go": 52,
    "test_beam_setup": 585,
    "test_beam_speakers": 46,
    "test_beam_status": 18,
    "test_beam_web": 27,
    "test_cast_pipe": 75,
    "test_caster": 1,
    "test_caster_media": 1,
    "test_config": 1,
    "test_dlna": 45,
    "test_harness": 1,
    "test_lg": 72,
    "test_lg_local": 2,
    "test_lg_screen": 11,
    "test_names": 28,
    "test_roku": 1,
    "test_screen": 228,
    "test_screen_setup": 201,
    "test_screen_tv": 406,
    "test_web_send": 1,
}
CONTRACT_GO_MACOS = {
    "test_beam_chromecast": 98,
    "test_beam_doctor": 12,
    "test_beam_lg_apps": 49,
    "test_beam_lg_pipe": 22,
    "test_beam_lg_screen": 37,
    "test_beam_lg_youtube": 128,
    "test_beam_library": 40,
    "test_beam_settings": 30,
    "test_beam_settings_go": 40,
    "test_beam_speakers": 43,
    "test_cast_pipe": 80,
    "test_dlna": 35,
    "test_lg": 72,
    "test_lg_local": 2,
    "test_lg_screen": 12,
    "test_names": 187,
}
CONTRACT_PYTHON = {m.removeprefix("contract."): s for m, s in UNIT_LINUX.items() if m.startswith("contract.")}

# name: (the directory discover starts at, shards, seconds per module). The shard counts must
# match the matrices in .github/workflows/ci.yml (a job with none is one shard): `run` refuses
# any other. Linux's unit tests and contract suite run as one job each, --parallel.
SUITES = {
    "unit-linux": ("tests", 1, UNIT_LINUX),
    "unit-macos": ("tests", 3, UNIT_MACOS),
    "contract-go": ("tests/contract", 1, CONTRACT_GO_LINUX),
    "contract-go-macos": ("tests/contract", 3, CONTRACT_GO_MACOS),
    "contract-twice": ("tests/contract", 2, CONTRACT_PYTHON),
}
UNLISTED = 1  # seconds, for a module not in the table

# Modules that can't run beside others (--parallel runs them after the rest, one at a time), named
# from tests/, and why. check fails when one is no module any suite discovers.
ALONE = {
    "contract.test_screen": "Sunshine's own ports: beam screen on fails when another module's Sunshine has them",
    "contract.test_screen_setup": "Sunshine's own ports: beam screen on fails when another module's Sunshine has them",
    "contract.test_screen_tv": "Sunshine's own ports: beam screen on fails when another module's Sunshine has them",
}


def leaves(suite):
    for t in suite:
        if isinstance(t, unittest.TestSuite):
            yield from leaves(t)
        else:
            yield t


def module_of(test):
    # A module that fails to import, or raises SkipTest as it does, is a stand-in test named
    # after the module, of a class unittest.loader makes
    if type(test).__module__ == "unittest.loader":
        return test._testMethodName
    return type(test).__module__


def discover(start):
    # As `python3 -m unittest discover -s START` run from the checkout: the checkout on sys.path
    # (where -m puts it), START added by discover itself
    if ROOT not in sys.path:
        sys.path.insert(0, ROOT)
    return unittest.TestLoader().discover(os.path.join(ROOT, start))


def shard_of(name, suite):
    """({module: shard index from 0}, the modules): heaviest first, each onto the lightest shard
    so far. Every module discovered gets a shard, listed in the weights or not."""
    _, shards, weights = SUITES[name]
    modules = sorted({module_of(t) for t in leaves(suite)})
    load = [0] * shards
    where = {}
    for m in sorted(modules, key=lambda m: (-weights.get(m, UNLISTED), m)):
        i = min(range(shards), key=lambda i: (load[i], i))
        where[m] = i
        load[i] += weights.get(m, UNLISTED)
    return where, modules


def keep(suite, wanted):
    """The suite with only the tests of the wanted modules, its nesting and order kept."""
    out = unittest.TestSuite()
    for t in suite:
        if isinstance(t, unittest.TestSuite):
            sub = keep(t, wanted)
            if sub.countTestCases():
                out.addTest(sub)
        elif module_of(t) in wanted:
            out.addTest(t)
    return out


def parse_shard(name, arg):
    """Shard index from 0, from I/N (I from 1) or job:J/T (J from 0, as strategy.job-index)."""
    if name not in SUITES:
        sys.exit(f"no suite {name!r}: one of {', '.join(SUITES)}")
    m = re.fullmatch(r"(job:)?(\d+)/(\d+)", arg)
    if not m:
        sys.exit(f"shard {arg!r}: I/N or job:J/T")
    i, n = int(m[2]) + (1 if m[1] else 0), int(m[3])
    if n != SUITES[name][1]:
        sys.exit(f"{name} has {SUITES[name][1]} shards in {__file__}, not {n}: change both together")
    if not 1 <= i <= n:
        sys.exit(f"{name} has no shard {arg}")
    return i - 1


def shard_suite(name, arg):
    """The shard's suite, or None (said on stderr) when it has no tests."""
    index = parse_shard(name, arg)
    suite = discover(SUITES[name][0])
    where, modules = shard_of(name, suite)
    wanted = {m for m in modules if where[m] == index}
    print(f"{name} shard {arg}: {' '.join(sorted(wanted)) or 'no modules'}", file=sys.stderr, flush=True)
    sub = keep(suite, wanted)
    if not sub.countTestCases():
        print(f"{name} shard {arg} has no tests", file=sys.stderr)
        return None
    return sub


MATRIX_ARG = "job:${{ strategy.job-index }}/${{ strategy.job-total }}"
# The only if a suite's job may have: the plan job's word that it isn't needed
PLANNED = {suite: "${{ !cancelled() && needs.plan.outputs." + out + " != 'false' }}" for suite, out in (
    ("unit-linux", "code"), ("contract-go", "full"), ("contract-twice", "twice"), ("unit-macos", "mac"),
    ("contract-go-macos", "mac"))}


def workflow_runs():
    """[(job, suite, shard argument, what would let it not run or not count)] for each
    test-shards.py run in ci.yml's steps, shell comments left out."""
    try:
        import yaml
    except ImportError:
        sys.exit("check reads ci.yml with PyYAML: uv run --no-project --with pyyaml python3 -B .github/test-shards.py check")
    with open(os.path.join(ROOT, ".github", "workflows", "ci.yml")) as f:
        workflow = yaml.safe_load(f)
    found = []
    for job_id, job in workflow["jobs"].items():
        for step in job.get("steps", []):
            for line in str(step.get("run", "")).splitlines():
                line = re.sub(r"(^|\s)#.*", "", line)  # a shell comment
                for name, arg in re.findall(r"test-shards\.py run (\S+) (" + re.escape(MATRIX_ARG) + r"|\S+)", line):
                    # Any if but the plan's, even `if: false`; a continue-on-error that isn't plainly false
                    escapes = [what for what, there in (
                        ("the job's continue-on-error", job.get("continue-on-error", False) is not False),
                        ("the job's if", "if" in job and not (job["if"] == PLANNED.get(name) and job.get("needs") == "plan")),
                        ("the step's continue-on-error", step.get("continue-on-error", False) is not False),
                        ("the step's if", "if" in step)) if there]
                    found.append((job_id, name, arg, escapes))
    return found


def check():
    bad = False
    runs = workflow_runs()
    for job_id, name, arg, escapes in runs:
        if name not in SUITES or arg != MATRIX_ARG:
            print(f"ci.yml's {job_id} runs {name} {arg}: it must be a suite here, with {MATRIX_ARG}")
            bad = True
        if escapes:
            print(f"ci.yml's {job_id} runs {name} under {', '.join(escapes)}: a shard must run, and fail its job")
            bad = True
    for name in sorted(set(SUITES) - {r[1] for r in runs}):
        print(f"ci.yml doesn't run {name}")
        bad = True
    alone = set()
    for name, (start, shards, _) in SUITES.items():
        whole = collections.Counter(t.id() for t in leaves(discover(start)))
        # Each shard as `run` makes it, numbered both ways: I/N by hand and job:J/T in CI
        for args in ([f"{i}/{shards}" for i in range(1, shards + 1)], [f"job:{j}/{shards}" for j in range(shards)]):
            union = collections.Counter()
            empty = []
            for arg in args:
                sub = shard_suite(name, arg)
                if sub is None:
                    empty.append(arg)
                else:
                    union.update(t.id() for t in leaves(sub))
            missing = sorted(whole - union)
            extra = sorted(union - whole)
            print(f"{name} as {args[0]}...: {sum(whole.values())} tests, {sum(union.values())} in its {shards} shard(s); "
                  f"in no shard: {len(missing)}; in two or not discovered: {len(extra)}; empty shards: {empty or 'none'}")
            for t in (missing + extra)[:10]:
                print(f"  {t}")
            bad |= bool(missing or extra or empty)
        # --parallel loads each module by its name: the same tests as discover finds in it
        suite = discover(start)
        for module in sorted({module_of(t) for t in leaves(suite)}):
            alone.add(alone_name(start, module))
            found = [t.id() for t in leaves(keep(suite, {module}))]
            loaded = [t.id() for t in leaves(load_module(start, module))]
            if found != loaded:
                print(f"{name}: {module} loaded by its name has {len(loaded)} tests, discover finds {len(found)}")
                bad = True
    for module in sorted(set(ALONE) - alone):
        print(f"ALONE has {module}, which no suite discovers")
        bad = True
    sys.exit(1 if bad else 0)


def alone_name(start, module):
    """The module as ALONE names it: from tests/."""
    prefix = os.path.relpath(os.path.join(ROOT, start), os.path.join(ROOT, "tests")).replace(os.sep, ".")
    return module if prefix == "." else f"{prefix}.{module}"


def load_module(start, module):
    """The module's tests as discover loads them: START first on sys.path, then the checkout. One
    that fails to import is a test that fails and says why, as in discover."""
    for path in (ROOT, os.path.join(ROOT, start)):
        if path in sys.path:
            sys.path.remove(path)
        sys.path.insert(0, path)
    loader = unittest.TestLoader()
    try:
        return loader.loadTestsFromName(module)
    except unittest.SkipTest as e:   # a module skipped whole, as discover has it
        return unittest.loader._make_skipped_test(module, e, loader.suiteClass)


def run_tests(suite, verbosity):
    # What `python3 -m unittest` does: warnings shown once each, unless -W was given
    runner = unittest.TextTestRunner(verbosity=verbosity, warnings=None if sys.warnoptions else "default")
    return runner.run(suite)


def run_module(start, module, verbosity, verdict):
    """One module, as --parallel runs it: unittest's verdict, and a run that did nothing fails.
    How many tests ran and were skipped go to the file verdict, which --parallel made for this run
    alone, not to the output, where a test could write the same."""
    result = run_tests(load_module(start, module), verbosity)
    with open(verdict, "w") as f:
        f.write(f"{result.testsRun} {len(result.skipped)}\n")
    return result.wasSuccessful() and (result.testsRun > 0 or len(result.skipped) > 0)


def run_parallel(start, modules, jobs, verbosity, out=sys.stdout):
    """Run each of modules ({name: tests discover finds in it}, heaviest first) in a process of its
    own, jobs at a time, then those in ALONE one at a time; print each one's output whole as it
    ends, and a table at the end. True when every one passed and ran all its tests."""
    import concurrent.futures
    import subprocess
    import tempfile
    import time

    on_github = os.environ.get("GITHUB_ACTIONS") == "true"
    together = [m for m in modules if alone_name(start, m) not in ALONE]
    by_itself = [m for m in modules if alone_name(start, m) in ALONE]

    def one(module):
        began = time.monotonic()
        with tempfile.TemporaryFile() as log, tempfile.TemporaryDirectory(prefix="test-shards-") as scratch:
            verdict = os.path.join(scratch, "verdict")   # a name nothing but this run knows
            code = subprocess.run([sys.executable, "-B", os.path.abspath(__file__), "module", start, module, verdict]
                                  + (["-v"] if verbosity > 1 else []), stdin=subprocess.DEVNULL, stdout=log,
                                  stderr=subprocess.STDOUT, cwd=ROOT, check=False).returncode
            log.seek(0)
            text = log.read().decode(errors="replace")
            try:
                with open(verdict) as f:
                    said = re.fullmatch(r"(\d+) (\d+)\n", f.read())
            except FileNotFoundError:
                said = None
        return module, code, text, said and said.groups(), time.monotonic() - began

    done = []

    def report(module, code, text, said, secs):
        # unittest's verdict (a class or module skipped whole counts as one skip, not its tests),
        # as long as the module got as far as saying so in its verdict file, and did something
        want = modules[module]
        if said and said[0] == said[1] == "0":
            why = "ran nothing"
        elif code != 0:
            why = f"exit {code}"
        elif not said:
            why = "it ended before its tests did"
        else:
            why = ""
        status = f"FAILED ({why})" if why else "ok"
        head = f"{module}: {status}, {want} tests in {secs:.0f} s"
        if on_github and not why:
            print(f"::group::{head}\n{text.rstrip()}\n::endgroup::", file=out, flush=True)
        else:
            if on_github:
                print(f"::error::{head}", file=out)
            print(f"===== {head}\n{text.rstrip()}\n===== end of {module}", file=out, flush=True)
        done.append((module, status, secs))

    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, jobs)) as pool:
        for future in concurrent.futures.as_completed([pool.submit(one, m) for m in together]):
            report(*future.result())
    for m in by_itself:
        report(*one(m))
    print(f"\n{len(done)} modules, {sum(modules.values())} tests, {jobs} at a time"
          + (f", then {len(by_itself)} alone" if by_itself else "") + ":", file=out)
    for module, status, secs in sorted(done, key=lambda d: -d[2]):
        print(f"  {secs:6.0f} s  {module}: {status}", file=out)
    return all(status == "ok" for _, status, _ in done)


def main(argv):
    if argv[:1] == ["check"] and len(argv) == 1:
        return check()
    if len(argv) >= 4 and argv[0] == "module":   # what --parallel runs for each module
        sys.exit(0 if run_module(argv[1], argv[2], 2 if "-v" in argv[4:] else 1, argv[3]) else 1)
    if len(argv) >= 3 and argv[0] in ("run", "list"):
        suite = shard_suite(argv[1], argv[2])
        if suite is None:
            sys.exit(1)
        if argv[0] == "list":
            for t in leaves(suite):
                print(t.id())
            return
        options = argv[3:]
        verbosity = 2 if "-v" in options else 1
        parallel = [o for o in options if re.fullmatch(r"--parallel(=[1-9]\d*)?", o)]
        if set(options) - {"-v"} - set(parallel):
            sys.exit(__doc__)
        if not parallel:
            sys.exit(0 if run_tests(suite, verbosity).wasSuccessful() else 1)
        jobs = int(parallel[-1].partition("=")[2] or os.cpu_count() or 1)
        start, _, weights = SUITES[argv[1]]
        counts = collections.Counter(module_of(t) for t in leaves(suite))
        modules = {m: counts[m] for m in sorted(counts, key=lambda m: (-weights.get(m, UNLISTED), m))}
        sys.exit(0 if run_parallel(start, modules, jobs, verbosity) else 1)
    sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
