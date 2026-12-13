#!/usr/bin/env python3
"""Split a unittest suite into CI shards by test module.

    python3 -B .github/test-shards.py run SUITE I/N [-v]   run shard I of N (I from 1)
    python3 -B .github/test-shards.py list SUITE I/N       print that shard's test ids
    python3 -B .github/test-shards.py check                every suite: each module in exactly one shard

A suite is what `python3 -m unittest discover -s START` finds, loaded the same way; a shard is
the tests of some of its modules, in discovery order. Modules go to shards by their seconds in
a main run (the tables below, from its CI log), heaviest first onto the lightest shard, so the split is
the same on every run. A module that isn't in its table yet (a new test file) still gets a
shard: it counts as UNLISTED seconds, as do the modules that took a second or less. Re-balance
by updating the tables from a main run's log.
"""

import sys
import os
import unittest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# Seconds per module in main run 49053882370, by suite
UNIT_LINUX = {
    "contract.test_beam_androidtv": 269, "contract.test_beam_cec": 96, "contract.test_beam_chromecast": 89,
    "contract.test_beam_lg": 88, "contract.test_beam_lg_apps": 89, "contract.test_beam_lg_pipe": 22,
    "contract.test_beam_lg_screen": 73, "contract.test_beam_lg_youtube": 83, "contract.test_beam_samsung": 160,
    "contract.test_beam_speakers": 93, "contract.test_cast_pipe": 31, "contract.test_config": 12,
    "contract.test_dlna": 43, "contract.test_lg": 108, "contract.test_lg_local": 11, "contract.test_lg_screen": 23,
    "test_androidtv_adb": 17, "test_apps": 2, "test_beam": 45, "test_broadcast": 68, "test_cast_service": 10,
    "test_cectv": 25, "test_chromecast": 11, "test_completions": 43, "test_emulator_script": 28,
    "test_library": 6, "test_links": 5, "test_log": 38, "test_mcp": 13, "test_no_discovery": 6,
    "test_screensetup": 12, "test_sleep": 18, "test_sonos": 9, "test_speaker": 40, "test_stdin": 21,
    "test_tv_emulator": 7, "test_web": 8, "test_ytlounge": 18,
}
UNIT_MACOS = {
    "contract.test_beam_speakers": 75, "contract.test_config": 39, "contract.test_dlna": 239,
    "contract.test_web_send": 39, "test_androidtv_adb": 29, "test_apps": 6, "test_beam": 79, "test_broadcast": 77,
    "test_cast_service": 13, "test_cectv": 7, "test_chromecast": 18, "test_completions": 65,
    "test_emulator_script": 29, "test_heos_sim": 35, "test_library": 8, "test_links": 17, "test_log": 182,
    "test_mcp": 24, "test_no_discovery": 5, "test_screensetup": 13, "test_sleep": 38, "test_sonos": 13,
    "test_speaker": 50, "test_stdin": 22, "test_web": 43, "test_ytlounge": 19,
}
CONTRACT_GO_MACOS = {
    "test_beam_androidtv": 48, "test_beam_chromecast": 66, "test_beam_lg": 99, "test_beam_lg_apps": 66,
    "test_beam_lg_pipe": 23, "test_beam_lg_screen": 33, "test_beam_lg_youtube": 59, "test_beam_samsung": 195,
    "test_beam_speakers": 120, "test_dlna": 69,
}
CONTRACT_PYTHON = {m.removeprefix("contract."): s for m, s in UNIT_LINUX.items() if m.startswith("contract.")}

# name: (the directory discover starts at, shards, seconds per module). The shard counts must
# match the matrices in .github/workflows/ci.yml: `run` refuses any other.
SUITES = {
    "unit-linux": ("tests", 4, UNIT_LINUX),
    "unit-macos": ("tests", 3, UNIT_MACOS),
    "contract-go-macos": ("tests/contract", 2, CONTRACT_GO_MACOS),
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
    # A module that fails to import is a stand-in test named after the module
    if isinstance(test, unittest.loader._FailedTest):
        return test._testMethodName
    return type(test).__module__


def discover(start):
    # As `python3 -m unittest discover -s START` run from the checkout: the checkout first on
    # sys.path (where -m puts it), START added by discover itself
    sys.path[0] = os.getcwd()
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
    if name not in SUITES:
        sys.exit(f"no suite {name!r}: one of {', '.join(SUITES)}")
    i, _, n = arg.partition("/")
    i, n = int(i), int(n)
    if n != SUITES[name][1]:
        sys.exit(f"{name} has {SUITES[name][1]} shards in {__file__}, not {n}: change both together")
    if not 1 <= i <= n:
        sys.exit(f"shard {i} of {n}?")
    return i - 1


def shard_suite(name, arg):
    index = parse_shard(name, arg)
    suite = discover(SUITES[name][0])
    where, modules = shard_of(name, suite)
    wanted = {m for m in modules if where[m] == index}
    print(f"{name} shard {arg}: {' '.join(sorted(wanted)) or 'no modules'}", file=sys.stderr, flush=True)
    return keep(suite, wanted)


def check():
    bad = False
    for name, (start, shards, _) in SUITES.items():
        suite = discover(start)
        all_ids = [t.id() for t in leaves(suite)]
        modules = {module_of(t) for t in leaves(suite)}
        where, _ = shard_of(name, suite)
        counts = {m: 0 for m in modules}
        shard_ids = []
        for i in range(shards):
            sub = keep(suite, {m for m in modules if where[m] == i})
            for t in leaves(sub):
                shard_ids.append(t.id())
            for m in {module_of(t) for t in leaves(sub)}:
                counts[m] += 1
        missing = sorted(m for m, c in counts.items() if c == 0)
        twice = sorted(m for m, c in counts.items() if c > 1)
        same = sorted(all_ids) == sorted(shard_ids)
        print(f"{name}: {len(modules)} modules, {len(all_ids)} tests in {shards} shard(s); "
              f"in no shard: {missing or 'none'}; in two: {twice or 'none'}; same tests: {same}")
        bad |= bool(missing or twice or not same)
    sys.exit(1 if bad else 0)


def main(argv):
    if argv[:1] == ["check"] and len(argv) == 1:
        return check()
    if len(argv) >= 3 and argv[0] in ("run", "list"):
        suite = shard_suite(argv[1], argv[2])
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
