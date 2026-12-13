#!/usr/bin/env python3
"""Split a unittest suite into CI shards by test module.

    python3 -B .github/test-shards.py run SUITE SHARD [-v]   run a shard
    python3 -B .github/test-shards.py list SUITE SHARD       print its test ids
    python3 -B .github/test-shards.py check                  check every suite's shards (below)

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
# test modules then rarely conflict here. Linux's are main run 49053882370's (test_beam_discover, _logs and _settings: run
# 49110723421's, with the tests added since; _scenes, _setup and _status: on a developer's computer)
UNIT_LINUX = {
    "contract.test_beam_androidtv": 269,
    "contract.test_beam_cec": 96,
    "contract.test_beam_chromecast": 89,
    "contract.test_beam_discover": 66,
    "contract.test_beam_lg": 88,
    "contract.test_beam_lg_apps": 89,
    "contract.test_beam_lg_pipe": 22,
    "contract.test_beam_lg_screen": 73,
    "contract.test_beam_lg_youtube": 83,
    "contract.test_beam_library": 42,
    "contract.test_beam_logs": 3,
    "contract.test_beam_scenes": 18,
    "contract.test_beam_settings": 19,
    "contract.test_beam_setup": 170,
    "contract.test_beam_speakers": 93,
    "contract.test_beam_status": 25,
    "contract.test_cast_pipe": 100,
    "contract.test_cast_search": 24,
    "contract.test_caster": 260,
    "contract.test_caster_media": 190,
    "contract.test_config": 12,
    "contract.test_dlna": 43,
    "contract.test_lg": 108,
    "contract.test_lg_local": 11,
    "contract.test_lg_screen": 23,
    "contract.test_screen": 120,
    "contract.test_screen_tv": 20,
    "test_androidtv_adb": 17,
    "test_apps": 2,
    "test_beam": 45,
    "test_broadcast": 68,
    "test_cast_service": 10,
    "test_chromecast": 11,
    "test_completions": 43,
    "test_emulator_script": 28,
    "test_library": 6,
    "test_links": 5,
    "test_log": 38,
    "test_mcp": 13,
    "test_no_discovery": 6,
    "test_screensetup": 12,
    "test_sleep": 18,
    "test_speaker": 5,
    "test_stdin": 21,
    "test_tv_emulator": 7,
    "test_web": 8,
}
# macOS's are medians of the runs 49118506740, 49118571661, 49119684366 and 49122516858
# (test_cast_pipe against beam-core: 49119684366 only, the one that ran it). test_caster and
# test_caster_media are estimates, from Linux's: no macOS run has finished with them yet
UNIT_MACOS = {
    "contract.test_beam_library": 60,
    "contract.test_beam_logs": 8,
    "contract.test_beam_samsung": 3,
    "contract.test_beam_settings": 42,
    "contract.test_beam_speakers": 73,
    "contract.test_caster": 300,
    "contract.test_caster_media": 230,
    "contract.test_config": 28,
    "contract.test_dlna": 189,
    "contract.test_lg_screen": 18,
    "contract.test_names": 38,
    "contract.test_screen": 36,
    "contract.test_screen_tv": 2,
    "contract.test_web_send": 2,
    "test_androidtv_adb": 18,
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
    "test_mcp": 16,
    "test_roku_sim": 3,
    "test_screensetup": 12,
    "test_sleep": 28,
    "test_speaker": 7,
    "test_stdin": 23,
    "test_web": 44,
}
CONTRACT_GO_MACOS = {
    "test_beam_androidtv": 530,
    "test_beam_cec": 17,
    "test_beam_chromecast": 98,
    "test_beam_lg": 111,
    "test_beam_lg_apps": 49,
    "test_beam_lg_pipe": 22,
    "test_beam_lg_screen": 37,
    "test_beam_lg_youtube": 128,
    "test_beam_library": 10,
    "test_beam_logs": 10,
    "test_beam_samsung": 244,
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
# match the matrices in .github/workflows/ci.yml: `run` refuses any other.
SUITES = {
    "unit-linux": ("tests", 4, UNIT_LINUX),
    "unit-macos": ("tests", 3, UNIT_MACOS),
    "contract-go-macos": ("tests/contract", 3, CONTRACT_GO_MACOS),
    "contract-twice": ("tests/contract", 2, CONTRACT_PYTHON),
}
UNLISTED = 1  # seconds, for a module not in the table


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
IF_CODE = "${{ !cancelled() && needs.plan.outputs.code != 'false' }}"
IF_MAC = "${{ !cancelled() && needs.plan.outputs.mac != 'false' }}"
PLANNED = {"unit-linux": IF_CODE, "contract-twice": IF_CODE, "unit-macos": IF_MAC, "contract-go-macos": IF_MAC}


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
    sys.exit(1 if bad else 0)


def main(argv):
    if argv[:1] == ["check"] and len(argv) == 1:
        return check()
    if len(argv) >= 3 and argv[0] in ("run", "list"):
        suite = shard_suite(argv[1], argv[2])
        if suite is None:
            sys.exit(1)
        if argv[0] == "list":
            for t in leaves(suite):
                print(t.id())
            return
        verbosity = 2 if "-v" in argv[3:] else 1
        # What `python3 -m unittest` does: warnings shown once each, unless -W was given
        runner = unittest.TextTestRunner(verbosity=verbosity, warnings=None if sys.warnoptions else "default")
        result = runner.run(suite)
        sys.exit(0 if result.wasSuccessful() else 1)
    sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
