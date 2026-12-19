"""What CI runs for each event (.github/ci-plan.sh), and that ci.yml's required checks can't
pass because a job was skipped for any other reason."""

import importlib.util
import io
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"  # these tests never look for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parent.parent
PLAN = ROOT / ".github" / "ci-plan.sh"
SHARDS = ROOT / ".github" / "test-shards.py"
WORKFLOW = ROOT / ".github" / "workflows" / "ci.yml"

# What the plan says, in its order: code, mac, draft, full, pkg, twice
OUTPUTS = ("code", "mac", "draft", "full", "pkg", "twice")


def said(code="true", mac="true", draft="false", full="true", pkg="true", twice="true"):
    return (code, mac, draft, full, pkg, twice)


ALL = said()
# A push to main: Linux's jobs, the packages, and two overlapping LG/DLNA contract runs.
PUSH = said(mac="false")
# A pull request into main that's ready: Linux's jobs; the packages only for a change to them
PR = said(mac="false", pkg="false", twice="false")
PR_PKG = said(mac="false", twice="false")
PR_MAC = said(pkg="false", twice="false")
PR_MAC_PKG = said(twice="false")
CHECKS = said(code="false", mac="false", full="false", pkg="false", twice="false")
# A draft: the checks, the unit tests and the Go core's
DRAFT = said(mac="false", draft="true", full="false", pkg="false", twice="false")
DRAFT_CHECKS = said(code="false", mac="false", draft="true", full="false", pkg="false", twice="false")
# A draft's test and macos go by other names, so they aren't the required checks. (A name is worked
# out only for a job that runs: a skipped one shows the expression itself.)
DRAFT_MACOS_NAME = "${{ github.event.pull_request.draft && 'macos (runs once this is ready for review)' || 'macos' }}"
DRAFT_TEST_NAME = "${{ github.event.pull_request.draft && 'test (the contract suites run once this is ready for review)' || 'test' }}"


@unittest.skipUnless(PLAN.exists() and WORKFLOW.exists(), "a package's source without .github")
class Plan(unittest.TestCase):
    def plan(self, event, *changes, base="main", draft=None):
        """Each change is "STATUS<tab>file", a plain file's, or a whole raw line."""
        modes = {"M": ":100644 100644 1a2b 3c4d", "A": ":000000 100644 0000 3c4d", "D": ":100644 000000 1a2b 0000",
                 "T": ":100644 120000 1a2b 3c4d", "X": ":100755 100755 1a2b 3c4d"}
        lines = [c if c[1:2] != "\t" else f"{modes[c[0]]} {'M' if c[0] == 'X' else c[0]}\t{c[2:]}" for c in changes]
        args = ([event, base] if event else []) + ([] if draft is None else [draft])
        r = subprocess.run(["bash", str(PLAN), *args], text=True, capture_output=True,
                           input="".join(f"{line}\n" for line in lines), check=True)
        out = dict(line.split("=") for line in r.stdout.splitlines())
        self.assertEqual(list(out), list(OUTPUTS))
        return tuple(out[k] for k in OUTPUTS)

    def test_events(self):
        self.assertEqual(self.plan("push"), PUSH)
        for event in ("schedule", "workflow_dispatch", "merge_group", None):
            self.assertEqual(self.plan(event), ALL, event)

    def test_documentation_alone(self):
        self.assertEqual(self.plan("pull_request", "M\tdocs/go-redesign.md"), CHECKS)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", "A\tdocs/new.md"), CHECKS)

    def test_a_draft_gets_the_checks_unit_and_go_alone(self):
        for change, base in (("M\t.local/bin/beam", "main"), ("M\tdocs/install.md", "main"), ("M\tREADME.md", "other"),
                             ("M\tflake.nix", "main"), ("M\tmacos/Package.swift", "main")):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change, base=base, draft="true"), DRAFT)
        self.assertEqual(self.plan("pull_request", "M\t.local/bin/beam", draft="false"), PR)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", base="other", draft="false"), ALL)
        self.assertEqual(self.plan("pull_request", draft="true"), DRAFT)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", draft="true"), DRAFT_CHECKS)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", draft="false"), CHECKS)

    def test_a_draft_state_it_doesnt_know_is_none(self):
        for draft in ("", "True", "null", "1", "draft"):
            self.assertEqual(self.plan("pull_request", "M\t.local/bin/beam", draft=draft), PR, draft)
            self.assertEqual(self.plan("pull_request", "M\tmacos/Package.swift", draft=draft), PR_MAC, draft)

    def test_what_is_macos_own_gets_the_macs(self):
        for change in ("M\tmacos/Sources/Beam/Shell.swift", "A\tmacos/README.md", "D\tmacos/test-shell.sh",
                       "M\tcore/internal/shared/term/term_darwin.go",
                       "A\tcore/internal/contract/cec/offlinux_darwin_test.go",
                       "M\tdocs/macOS.sh", "M\tapps/Panel.swift"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), PR_MAC)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tcore/internal/cli/cli.go"), PR_MAC)
        # The formula and the jobs are the packages' too; a name it can't read, anything's
        for change in ("M\tpackaging/homebrew/beam.rb", "M\t.github/workflows/ci.yml",
                       ':100644 100644 1a2b 3c4d M\t"docs/caf\\303\\251.md"', "README.md", ""):  # not known
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), PR_MAC_PKG)
        # A document about it is still only a document
        self.assertEqual(self.plan("pull_request", "M\tdocs/macos.md"), CHECKS)

    def test_what_is_the_packages_own_builds_them(self):
        for change in ("M\tflake.nix", "M\tflake.lock", "M\tinstall.sh", "M\t.stow-local-ignore",
                       "M\tdocs/install.md", "M\tscripts/distro-check", "A\tnix/module.nix",
                       "M\tpackaging/aur/beam-tv/PKGBUILD", "M\tpackaging/aur/install-files.sh",
                       "M\tpackaging/aur/beam-tv-bin/PKGBUILD", "M\tcore/go.mod",
                       "M\tcore/go.sum",  # Nix's vendor hash
                       "M\ttests/own-network.sh",
                       "M\t.github/ci-plan.sh", "M\t.github/apt-install.sh",
                       # what the packages copy: a file more or less, or one that's now a program or a link
                       "A\t.local/bin/newtool", "D\t.local/share/beam/tvcommon.py", "A\t.config/fish/completions/x.fish",
                       "D\t.config/omarchy/plugins/eyad.beam/Old.qml", "A\texamples/scenes/movie",
                       "A\tskills/beam/extra.md", "T\t.local/bin/cast",
                       ":100644 100755 1a2b 3c4d M\t.local/share/beam/tvcommon.py",
                       ":100755 100644 1a2b 3c4d M\t.local/bin/beam"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), PR_PKG)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tcore/internal/cli/cli.go"), PR_PKG)
                self.assertEqual(self.plan("pull_request", change, draft="true"), DRAFT)

    def test_what_is_in_a_file_the_packages_copy_is_the_tests(self):
        for change in ("M\t.local/share/beam/tvcommon.py", "X\t.local/bin/beam", "M\t.config/fish/completions/beam.fish",
                       "M\t.config/omarchy/plugins/eyad.beam/Service.qml", "M\texamples/config",
                       "M\tskills/beam/SKILL.md", "M\tcore/internal/cli/cli.go", "A\tcore/x.go",
                       "M\ttests/test_beam.py", "M\tscripts/tv-emulator", "M\trequirements-dev.txt",
                       "M\t.github/test-shards.py", "M\t.github/workflows/emulators.yml", "M\tLICENSE"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), PR)

    def test_marking_a_draft_ready_gets_the_full_run(self):
        # ready_for_review is a pull_request event whose draft is false: the same changes, planned
        # again, now get the contract suites (and the packages and Macs, when they're due)
        for change, ready in (("M\tcore/internal/cli/cli.go", PR), ("M\tinstall.sh", PR_PKG),
                              ("M\tmacos/Sources/Beam/Shell.swift", PR_MAC), ("M\t.github/workflows/ci.yml", PR_MAC_PKG)):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change, draft="true"), DRAFT)
                self.assertEqual(self.plan("pull_request", change, draft="false"), ready)
                self.assertEqual(ready[OUTPUTS.index("full")], "true")

    def test_only_a_pull_request_is_a_draft(self):
        self.assertEqual(self.plan("push", draft="true"), PUSH)
        for event in ("schedule", "workflow_dispatch", "merge_group"):
            self.assertEqual(self.plan(event, draft="true"), ALL, event)

    def test_documentation_into_another_branch_gets_everything(self):
        # That branch's own changes would come with it, and its checks would count for main
        for base in ("go-beam-2e", "master", "main2", ""):
            self.assertEqual(self.plan("pull_request", "M\tdocs/go-redesign.md", base=base), ALL, base)

    def test_anything_else_gets_linux(self):
        for change in ("M\tcore/internal/cli/cli.go", "M\t.local/bin/beam", "M\trequirements-dev.txt", "M\tLICENSE",
                       "M\tskills/beam/SKILL.md",     # tests read it
                       "M\ttests/README.md", "M\tdocs/x.sh", "M\tdocs/md", "D\tREADME.md",
                       "D\tdocs/configuration.md", "T\tREADME.md",
                       ":000000 120000 0000 3c4d A\tdocs/link.md",       # a symlink
                       ":000000 160000 0000 3c4d A\tdocs/module.md",     # a submodule
                       ":100644 100755 1a2b 3c4d M\tREADME.md",          # a program
                       ":100755 100644 1a2b 3c4d M\tREADME.md"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), PR)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tdocs/a.md"), PR)

    def test_no_changes_listed_gets_everything(self):
        self.assertEqual(self.plan("pull_request"), ALL)
        self.assertEqual(self.plan("pull_request", draft="false"), ALL)


@unittest.skipUnless(WORKFLOW.exists(), "a package's source without .github")
class Workflow(unittest.TestCase):
    """Branch protection requires test, macos, nix, macos-app and homebrew."""

    @classmethod
    def setUpClass(cls):
        cls.head, jobs = WORKFLOW.read_text().split("\njobs:\n", 1)
        parts = re.split(r"^  ([a-z][a-z0-9-]*):\n", jobs, flags=re.M)
        cls.jobs = dict(zip(parts[1::2], parts[2::2], strict=True))

    def test_marking_it_ready_starts_a_run(self):
        # The three it has by default, and that: without it, a draft would never get its Macs
        types = re.search(r"(?m)^  pull_request:\n    types: \[(.*?)\]", self.head)[1].split(", ")
        self.assertEqual(sorted(types), ["opened", "ready_for_review", "reopened", "synchronize"])
        # ... which takes the draft's run's place: one group a pull request
        self.assertIn("\n  group: ${{ github.workflow }}-${{ github.event.pull_request.number || ", self.head)
        self.assertIn("\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n", self.head)

    # Which of the plan's outputs each job runs by
    BY = {"unit": "code", "go": "code", "contract-one-loopback": "code", "contract-go": "full", "e2e": "full",
          "nix": "pkg", "distros": "pkg", "macos-unit": "mac", "macos-contract-go": "mac", "macos-app": "mac",
          "homebrew": "mac"}

    def test_jobs_are_skipped_only_by_the_plan(self):
        want = {"plan": None, "checks": None, "test": "always()", "macos": "always()"}
        self.assertEqual(set(self.jobs), set(want) | set(self.BY))
        for name, body in self.jobs.items():
            out = self.BY.get(name)
            found = re.findall(r"^    if: (.*)$", body, re.M)
            with self.subTest(name):
                if name in want:
                    self.assertEqual(found, [want[name]] if want[name] else [])
                else:
                    self.assertEqual(found, ["${{ !cancelled() && needs.plan.outputs." + out + " != 'false' }}"])
                    self.assertRegex(body, r"(?m)^    needs: plan$")
        self.assertLessEqual({"nix", "macos-app", "homebrew", "unit", "contract-go"}, set(self.jobs))

    def test_required_jobs_count(self):
        # Under their own names, and failing when they fail
        for name in ("plan", "checks", "test", "macos", "nix", "macos-app", "homebrew"):
            job = self.jobs[name].split("    steps:\n", 1)[0]
            if name == "macos":
                job = job.replace("\n    name: " + DRAFT_MACOS_NAME + "\n", "\n")
            if name == "test":
                job = job.replace("\n    name: " + DRAFT_TEST_NAME + "\n", "\n")
            self.assertNotRegex(job, r"(?m)^    (name|continue-on-error|strategy):", name)

    def test_a_drafts_macos_goes_by_another_name(self):
        # A draft's skipped macos would count as passed after it's marked ready, until the new run's
        # Macs are done (half an hour): under another name, the required macos waits for that run
        self.assertIn("\n    name: " + DRAFT_MACOS_NAME + "\n", self.jobs["macos"])
        self.assertIn("&& 'macos (runs once this is ready for review)' || 'macos' }}", DRAFT_MACOS_NAME)

    def test_a_drafts_test_goes_by_another_name(self):
        # A draft's test passes without the contract suites (the plan skips them): under the required
        # name it would count after the pull request is marked ready, until the new run's test is
        # done. Under another, the required test waits for the run that has them.
        self.assertIn("\n    name: " + DRAFT_TEST_NAME + "\n", self.jobs["test"])
        self.assertIn("&& 'test (the contract suites run once this is ready for review)' || 'test' }}", DRAFT_TEST_NAME)

    def test_the_contract_tests_run_the_macs_way_beside_go(self):
        # macOS has one loopback address: a test that starts two simulators must skip there. Most
        # pull requests run no Mac jobs, so a Linux run with one address checks it first: in a job
        # of its own, beside go (the longest), so it adds no time; one that blocks a merge (test)
        job = self.jobs["contract-one-loopback"]
        self.assertNotIn("BEAM_TEST_ONE_LOOPBACK", self.jobs["go"])
        self.assertRegex(job, r"(?m)^        run: BEAM_CONTRACT_STRICT=1 BEAM_TEST_OWN_NETWORK=1 BEAM_TEST_ONE_LOOPBACK=1 "
                              r"go test -timeout \d+m \./internal/contract/\.\.\.$")
        # with a timeout of its own: with one address, the suites on a TV's fixed ports take
        # turns across packages, and contract/lg alone passed Go's default 10 minutes (#403)
        self.assertIn("        working-directory: core\n", job)
        # Only what it needs: what go's contract tests need, and none of go's other steps
        for step in ("sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0\n",
                     "sudo sysctl -w net.ipv4.ip_local_reserved_ports=47984,47989,47990,48010\n",
                     ".github/apt-install.sh --no-install-recommends dbus-daemon\n"):
            self.assertIn(step, job)
        for step in ("go vet", "ffmpeg", "setup-uv", "TestParity_", "go build", "-race"):
            self.assertNotIn(step, job)
        self.assertIn("contract-one-loopback", re.search(r"(?m)^    needs: \[(.*)\]$", self.jobs["test"])[1].split(", "))

    def test_go_contract_suites_use_packaged_beam(self):
        check_phase = (ROOT / "flake.nix").read_text().split("checkPhase = ", 1)[1].split("runHook postCheck", 1)[0]
        for name, body, artifact in (
            ("Linux CI", self.jobs["contract-go"], '"$GITHUB_WORKSPACE/.local/bin/beam"'),
            ("Linux Nix package", check_phase, "${beam-core}/bin/beam"),
        ):
            with self.subTest(check=name):
                commands = body.replace("\\\n", " ").splitlines()
                runs = [line.split() for line in commands if re.search(r"\bgo (?:-C core )?test\b", line)
                        and "./internal/contract/..." in line.split()]
                self.assertEqual(len(runs), 1, "expected one Go contract test invocation")
                self.assertLessEqual({f"BEAM_BIN={artifact}", "-count=1",
                                      "BEAM_CONTRACT_STRICT=1", "BEAM_TEST_OWN_NETWORK=1"}, set(runs[0]))

    def test_obsolete_full_duplicate_contract_job_is_retired(self):
        self.assertNotIn("contract-twice", self.jobs)
        self.assertNotIn("test-shards.py run contract-twice", WORKFLOW.read_text())
        self.assertNotIn('"contract-twice":', SHARDS.read_text())

    def test_overlapping_fixed_port_contracts_use_the_packaged_binary(self):
        job = self.jobs["contract-go"]
        name = "      - name: LG and DLNA fixed ports in two overlapping runs\n"
        self.assertIn(name, job)
        step = job.split(name, 1)[1].split("\n      - ", 1)[0]
        self.assertIn("if: needs.plan.outputs.twice != 'false'", step)
        self.assertIn("working-directory: core", step)
        self.assertIn('BEAM_BIN: ${{ github.workspace }}/.local/bin/beam', step)
        self.assertIn('BEAM_CONTRACT_STRICT: "1"', step)
        self.assertIn('BEAM_TEST_OWN_NETWORK: "1"', step)
        self.assertNotIn("BEAM_IMPL", step)
        self.assertNotIn("test-shards.py", step)
        selected = "^(TestStatus|TestStatus_JSONNamesTheAppOnScreen|TestStatusJSON|TestVolume)$"
        self.assertIn(f"selected='{selected}'", step)
        command = 'go test -count=1 -p 1 -v -run "$selected" ./internal/contract/lg ./internal/contract/dlna'
        self.assertEqual(step.count(command), 2)
        self.assertIn("& one=$!", step)
        self.assertIn("& two=$!", step)
        self.assertIn('wait "$one" || status=1', step)
        self.assertIn('wait "$two" || status=1', step)
        self.assertIn('exit "$status"', step)

        # Every test named by the narrowed expression must still exist. A
        # stale filter must never succeed without exercising the port users.
        for area, names in (
            ("lg", ("TestStatus", "TestStatus_JSONNamesTheAppOnScreen")),
            ("dlna", ("TestStatus", "TestStatusJSON", "TestVolume")),
        ):
            sources = "\n".join(path.read_text() for path in (ROOT / "core/internal/contract" / area).glob("*_test.go"))
            for test_name in names:
                self.assertRegex(sources, rf"(?m)^func {test_name}\(")

    def test_nix_python_tests_use_the_packaged_binary(self):
        phase = (ROOT / "flake.nix").read_text().split("checkPhase = ", 1)[1].split("runHook postCheck", 1)[0]
        export = "export BEAM_BIN=${beam-core}/bin/beam"
        self.assertIn(export, phase)
        self.assertLess(phase.index(export), phase.index("unittest discover -s tests"))
        self.assertIn("unittest discover -s tests/contract", phase)

    def test_marking_ready_starts_a_run_that_replaces_the_drafts(self):
        # So a draft's light test is never the one that counts: marking it ready runs CI again
        # (ready_for_review), with the event's own draft flag, cancelling a draft run still going;
        # that run's test is the one named test, and the plan can't make it light (test_linux)
        self.assertIn("ready_for_review", re.search(r"(?m)^  pull_request:\n    types: \[(.*?)\]", self.head)[1])
        self.assertIn("\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n", self.head)
        self.assertIn("\n  group: ${{ github.workflow }}-${{ github.event.pull_request.number || ", self.head)
        self.assertIn('          DRAFT: ${{ github.event.pull_request.draft }}\n', self.jobs["plan"])
        self.assertIn("          EVENT_DRAFT: ${{ github.event.pull_request.draft }}\n", self.jobs["test"])

    def test_plan_gets_the_event(self):
        job = self.jobs["plan"]
        self.assertEqual(re.findall(r"^      (\w+): (.*)$", job.split("    steps:\n")[0], re.M),
                         [(k, "${{ steps.plan.outputs." + k + " }}") for k in OUTPUTS])
        self.assertEqual(re.findall(r"^          ([A-Z]+): (.*)$", job, re.M),
                         [("EVENT", "${{ github.event_name }}"), ("BASE", "${{ github.base_ref }}"),
                          ("DRAFT", "${{ github.event.pull_request.draft }}")])
        self.assertIn("        id: plan\n", job)
        self.assertRegex(job, r"(?m)^          fetch-depth: 2\b")

    def planned(self, event, change=None, base="main", depth=True, draft=""):
        """The plan step's own script, on a pull request's merge commit with main moved on."""
        with tempfile.TemporaryDirectory() as tmp:
            repo, out = pathlib.Path(tmp, "repo"), pathlib.Path(tmp, "out")

            def git(*args):
                subprocess.run(["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@example.com",
                                "-c", "commit.gpgsign=false", *args], check=True, capture_output=True)

            def write(name, text):
                (repo / name).parent.mkdir(parents=True, exist_ok=True)
                (repo / name).write_text(text)

            def commit():
                git("add", "-A")
                git("commit", "-q", "-m", "x")
            repo.mkdir()
            git("init", "-q", "-b", "main")
            write("code.sh", "echo a script, long enough for git to see it renamed\n" * 5)
            write("README.md", "a\n")
            (repo / ".github").mkdir()
            shutil.copy(PLAN, repo / ".github" / "ci-plan.sh")
            commit()
            if change:
                git("checkout", "-q", "-b", "pr")
                change(write, git)
                commit()
                git("checkout", "-q", "main")
                write("later.sh", "main moved on\n")  # not this pull request's
                commit()
                git("merge", "-q", "--no-ff", "-m", "merge", "pr")
            if not depth:
                subprocess.run(["git", "clone", "-q", "--depth", "1", repo.as_uri(), tmp + "/one"], check=True)
                repo = pathlib.Path(tmp, "one")
            script = textwrap.dedent(self.jobs["plan"].split("        run: |\n", 1)[1].split("\n\n", 1)[0])
            env = {"PATH": os.environ["PATH"], "HOME": tmp, "RUNNER_TEMP": tmp, "GITHUB_OUTPUT": str(out),
                   "EVENT": event, "BASE": base, "DRAFT": draft}
            r = subprocess.run(["bash", "-e", "-c", script], cwd=repo, env=env, capture_output=True, check=False)
            return r.returncode, out.read_text() if out.exists() else ""

    @unittest.skipUnless(shutil.which("git"), "needs git, which the Nix build hasn't")
    def test_plan_step(self):
        said = {p: (0, "".join(f"{k}={v}\n" for k, v in zip(OUTPUTS, p, strict=True)))
                for p in (ALL, PUSH, PR, PR_PKG, PR_MAC, CHECKS, DRAFT)}
        docs = lambda write, git: write("docs/new.md", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", docs), said[CHECKS])
        self.assertEqual(self.planned("pull_request", docs, base="other"), said[ALL])
        self.assertEqual(self.planned("pull_request", lambda write, git: write("code.sh", "b\n")), said[PR])
        self.assertEqual(self.planned("pull_request", lambda write, git: git("mv", "code.sh", "CODE.md")), said[PR])
        code = lambda write, git: write("code.sh", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", code, draft="false"), said[PR])
        mac = lambda write, git: write("macos/app.swift", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", mac, draft="false"), said[PR_MAC])
        package = lambda write, git: write("install.sh", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", package, draft="false"), said[PR_PKG])
        self.assertEqual(self.planned("pull_request", code, draft="true"), said[DRAFT])
        self.assertEqual(self.planned("pull_request", package, draft="true"), said[DRAFT])
        self.assertEqual(self.planned("push", base=""), said[PUSH])
        self.assertEqual(self.planned("schedule", base=""), said[ALL])

    @unittest.skipUnless(shutil.which("git"), "needs git, which the Nix build hasn't")
    def test_plan_step_without_the_diff_says_nothing(self):
        code, out = self.planned("pull_request", lambda write, git: write("README.md", "b\n"), depth=False)
        self.assertNotEqual(code, 0)
        self.assertEqual(out, "")

    def passes(self, job, **results):
        return self.ran(job, **results).returncode == 0

    def ran(self, job, **results):
        """The job's own script, run with these results, put in as GitHub does."""
        body = self.jobs[job]
        env = dict(re.findall(r"^          ([A-Z_]+): (.*)$", body, re.M))
        needs = re.search(r"^    needs: \[(.*)\]$", body, re.M)[1].split(", ")

        def value(m):
            if m[1] == "github.event.pull_request.draft":
                return results.get("event_draft", "")
            name, _, rest = m[1].removeprefix("needs.").partition(".")
            self.assertIn(name, needs)  # GitHub gives an empty string for a job not in needs
            return results.get(rest.removeprefix("outputs."), "") if rest != "result" else results[name.replace("-", "_")]
        env = {k: re.sub(r"\$\{\{ (\S+) \}\}", value, v) for k, v in env.items()}
        env["PATH"] = os.environ["PATH"]
        script = textwrap.dedent(body.split("        run: |\n", 1)[1].split("\n\n", 1)[0])
        return subprocess.run(["bash", "-e", "-c", script], env=env, capture_output=True, text=True, check=False)

    def test_linux(self):
        ok = dict(plan="success", checks="success", unit="success", contract_go="success", contract_one_loopback="success",
                  code="true", full="true", draft="false")
        self.assertTrue(self.passes("test", **ok))
        docs = dict(ok, unit="skipped", contract_go="skipped", contract_one_loopback="skipped", code="false", full="false")
        self.assertTrue(self.passes("test", **docs))
        draft = dict(ok, contract_go="skipped", full="false", draft="true", event_draft="true")
        self.assertTrue(self.passes("test", **draft))
        for job in ("plan", "checks", "unit", "contract_go", "contract_one_loopback"):
            for result in ("failure", "cancelled", "skipped", "success"):
                with self.subTest(job=job, result=result):
                    for case, skipped in ((ok, ()), (docs, ("unit", "contract_go", "contract_one_loopback")),
                                          (draft, ("contract_go",))):
                        if (case[job] if job in ("plan", "checks") else ("skipped" if job in skipped else "success")) \
                                == result:
                            continue
                        self.assertFalse(self.passes("test", **dict(case, **{job: result})))
        for case in (ok, docs, draft):   # a plan that doesn't say
            for out in ("code", "full", "draft"):
                self.assertFalse(self.passes("test", **dict(case, **{out: ""})), out)
        # The contract suites are planned without the unit tests: neither may be skipped unasked
        self.assertFalse(self.passes("test", **dict(ok, code="false")))
        self.assertFalse(self.passes("test", **dict(docs, full="true")))

    def test_a_drafts_test_passes_under_its_other_name_only(self):
        r = self.ran("test", plan="success", checks="success", unit="success", contract_go="skipped",
                     contract_one_loopback="success", code="true", full="false", draft="true", event_draft="true")
        self.assertEqual(r.returncode, 0)
        self.assertIn("the contract suites run when this is ready for review", r.stdout)
        # A plan that says draft for a job named test (the event says it isn't one) fails, rather
        # than pass unrun contract suites under the required name
        for event_draft in ("false", ""):
            with self.subTest(event_draft=event_draft):
                self.assertFalse(self.passes("test", plan="success", checks="success", unit="success",
                                             contract_go="skipped", contract_one_loopback="success", code="true",
                                             full="false", draft="true",
                                             event_draft=event_draft))

    def test_macos(self):
        ok = dict(plan="success", macos_unit="success", macos_contract_go="success", mac="true", draft="false")
        self.assertTrue(self.passes("macos", **ok))
        off = dict(ok, macos_unit="skipped", macos_contract_go="skipped", mac="false")
        self.assertTrue(self.passes("macos", **off))
        for job in ("plan", "macos_unit", "macos_contract_go"):
            for result in ("failure", "cancelled", "skipped"):
                with self.subTest(job=job, result=result):
                    self.assertFalse(self.passes("macos", **dict(ok, **{job: result})))
        self.assertFalse(self.passes("macos", **dict(ok, mac="")))
        self.assertFalse(self.passes("macos", **dict(off, mac="")))
        for results in (ok, off):   # a plan that doesn't say
            self.assertFalse(self.passes("macos", **dict(results, draft="")))

    def test_a_drafts_macos_passes_under_its_other_name(self):
        # No red for what only runs once it's ready: under its draft name, which isn't the required
        # macos, it passes. GitHub won't merge a draft, and marking it ready starts a new run whose
        # macos is the one that counts.
        for job in ("success", "skipped"):
            for mac in ("true", "false"):
                with self.subTest(job=job, mac=mac):
                    r = self.ran("macos", plan="success", macos_unit=job, macos_contract_go=job, mac=mac,
                                 draft="true", event_draft="true")
                    self.assertEqual(r.returncode, 0)
                    self.assertIn("the macOS jobs run when this is ready for review", r.stdout)
        # ... and only then: a plan that says draft for a job named macos (the event says it isn't
        # one) fails, rather than pass unrun Macs under the required name
        for event_draft in ("false", ""):
            with self.subTest(event_draft=event_draft):
                self.assertFalse(self.passes("macos", plan="success", macos_unit="skipped", macos_contract_go="skipped",
                                             mac="false", draft="true", event_draft=event_draft))

@unittest.skipUnless(SHARDS.exists(), "a package's source without .github")
class Shards(unittest.TestCase):
    def test_the_tables_have_a_module_a_line_sorted(self):
        # so branches that add or remove test modules rarely conflict there
        tables = re.findall(r"(?ms)^([A-Z_]+) = \{\n(.*?)^\}", SHARDS.read_text())
        self.assertEqual([name for name, _ in tables],
                         ["UNIT_LINUX", "UNIT_MACOS", "CONTRACT_GO_LINUX", "CONTRACT_GO_MACOS", "SUITES", "ALONE"])
        for name, body in tables:
            if name == "SUITES":
                continue
            with self.subTest(name):
                line = r'    "([\w.]+)": "[^"]+",' if name == "ALONE" else r'    "([\w.]+)": \d+,'
                modules = [re.fullmatch(line, text)[1] for text in body.splitlines()]
                self.assertEqual(modules, sorted(set(modules)))


@unittest.skipUnless(SHARDS.exists(), "a package's source without .github")
class EmptyMacContractSlices(unittest.TestCase):
    """Only unused direct Python contract slices can pass with no tests during the Go port."""

    @classmethod
    def setUpClass(cls):
        spec = importlib.util.spec_from_file_location("test_shards", SHARDS)
        cls.shards = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.shards)

    @staticmethod
    def discovered(*modules):
        return unittest.TestSuite(
            type("T", (unittest.TestCase,), {"__module__": module, "test_one": lambda self: None,
                                             "test_two": lambda self: None})(method)
            for module in modules for method in ("test_one", "test_two")
        )

    def test_every_remaining_module_is_in_one_slice(self):
        suite = self.discovered("test_dlna", "test_harness")
        with mock.patch.object(self.shards, "discover", return_value=suite):
            for args in (("1/3", "2/3", "3/3"), ("job:0/3", "job:1/3", "job:2/3")):
                with self.subTest(args=args):
                    slices = [self.shards.shard_suite("contract-go-macos", arg) for arg in args]
                    self.assertTrue(all(s is not None for s in slices))
                    self.assertEqual([s.countTestCases() for s in slices], [2, 2, 0])
                    self.assertCountEqual([t.id() for s in slices for t in self.shards.leaves(s)],
                                          [t.id() for t in self.shards.leaves(suite)])

    def test_check_accepts_only_the_needed_empty_slices(self):
        unit = self.discovered("a", "b", "contract.test_dlna", "contract.test_harness")
        contract = self.discovered("test_dlna", "test_harness")
        with mock.patch.object(self.shards, "discover", side_effect=lambda start: (
                unit if start == "tests" else contract)), \
                mock.patch.object(self.shards, "load_module", side_effect=lambda start, module: self.discovered(module)), \
                mock.patch.object(self.shards, "workflow_runs", return_value=[
                    (name, name, self.shards.MATRIX_ARG, []) for name in self.shards.SUITES]), \
                mock.patch("sys.stdout", new_callable=io.StringIO) as out:
            with self.assertRaises(SystemExit) as exited:
                self.shards.check()
            self.assertEqual(exited.exception.code, 0, out.getvalue())
            self.assertIn("expected empty slices: ['3/3']", out.getvalue())
            self.assertIn("expected empty slices: ['job:2/3']", out.getvalue())
            # A broken assignment that puts two modules together despite an
            # unused shard must still fail the checker.
            assign = self.shards.shard_of

            def pack(name, suite):
                where, modules = assign(name, suite)
                if name == "contract-go-macos":
                    where = dict.fromkeys(modules, 0)
                return where, modules

            with mock.patch.object(self.shards, "shard_of", side_effect=pack), self.assertRaises(SystemExit) as failed:
                self.shards.check()
            self.assertEqual(failed.exception.code, 1)
            self.assertIn("unexpected empty shards: ['2/3']", out.getvalue())

    def test_unused_slice_lists_and_runs_successfully(self):
        with mock.patch.object(self.shards, "discover", return_value=self.discovered("test_dlna")), \
                mock.patch.object(self.shards, "run_tests") as run_tests, \
                mock.patch.object(self.shards, "run_parallel") as run_parallel:
            for command in (["list"], ["run"], ["run", "--parallel=2"]):
                with self.subTest(command=command), mock.patch("sys.stderr", new_callable=io.StringIO) as err, \
                        mock.patch("sys.stdout", new_callable=io.StringIO) as out:
                    args = [command[0], "contract-go-macos", "job:2/3", *command[1:]]
                    if command[0] == "list":
                        self.shards.main(args)
                        self.assertEqual(out.getvalue(), "")
                    else:
                        with self.assertRaises(SystemExit) as exited:
                            self.shards.main(args)
                        self.assertEqual(exited.exception.code, 0)
                    self.assertIn("expected empty Python contract slice", err.getvalue())
            run_tests.assert_not_called()
            run_parallel.assert_not_called()

    def test_unit_empty_all_empty_and_missing_populated_slices_still_fail(self):
        with mock.patch.object(self.shards, "discover", return_value=self.discovered("test_dlna")):
            self.assertIsNone(self.shards.shard_suite("unit-macos", "job:2/3"))
            with mock.patch.object(self.shards, "keep", return_value=unittest.TestSuite()):
                self.assertIsNone(self.shards.shard_suite("contract-go-macos", "job:0/3"))
        with mock.patch.object(self.shards, "discover", return_value=self.discovered()):
            for name, (_, count, _) in self.shards.SUITES.items():
                with self.subTest(name=name):
                    self.assertIsNone(self.shards.shard_suite(name, f"job:0/{count}"))

    def test_failed_import_is_assigned_and_fails_its_slice(self):
        missing = "test_missing_for_empty_mac_contract_slices"
        suite = self.discovered("test_dlna")
        suite.addTest(unittest.TestLoader().loadTestsFromName(missing))
        with mock.patch.object(self.shards, "discover", return_value=suite):
            where, modules = self.shards.shard_of("contract-go-macos", suite)
            self.assertIn(missing, modules)
            with self.assertRaises(SystemExit) as exited, mock.patch("sys.stderr", new_callable=io.StringIO) as err:
                self.shards.main(["run", "contract-go-macos", f"job:{where[missing]}/3"])
            self.assertEqual(exited.exception.code, 1)
            self.assertIn("ModuleNotFoundError", err.getvalue())


@unittest.skipUnless(WORKFLOW.exists(), "a package's source without .github")
class OtherWorkflows(unittest.TestCase):
    """The emulator workflows run on pull requests too, and wait, as ci.yml's contract suites do,
    for one to be ready. None of their jobs is a required check."""

    def test_a_draft_runs_none_of_their_jobs_until_its_ready(self):
        for name in ("emulators.yml", "android-tv-emulator.yml"):
            with self.subTest(name):
                head, jobs = (WORKFLOW.parent / name).read_text().split("\njobs:\n", 1)
                types = re.search(r"(?m)^  pull_request:\n    types: \[(.*?)\]", head)[1].split(", ")
                self.assertEqual(sorted(types), ["opened", "ready_for_review", "reopened", "synchronize"])
                parts = re.split(r"^  ([a-z][a-z0-9-]*):\n", jobs, flags=re.M)
                self.assertTrue(parts[1::2])
                for job, body in zip(parts[1::2], parts[2::2], strict=True):
                    self.assertRegex(body, r"^(    #.*\n)*    if: \$\{\{ !github\.event\.pull_request\.draft \}\}\n", job)


@unittest.skipUnless(SHARDS.exists(), "a package's source without .github")
class UnitCoversTheContractSuite(unittest.TestCase):
    def test_every_contract_module_is_in_the_unit_tests(self):
        # The unit job discovers retained contract modules as well.
        spec = importlib.util.spec_from_file_location("test_shards", SHARDS)
        shards = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(shards)
        self.assertEqual(shards.SUITES["unit-linux"][0], "tests")
        self.assertEqual(shards.SUITES["contract-go"][0], "tests/contract")
        self.assertNotIn("contract-twice", shards.SUITES)
        modules = {p.stem for p in (ROOT / "tests" / "contract").glob("test*.py")}
        self.assertTrue(modules)  # fewer as the suites move to Go (#197); none left, and this test goes too
        unit = {shards.module_of(t) for t in shards.leaves(shards.discover("tests"))}
        self.assertLessEqual({f"contract.{m}" for m in modules}, unit)


@unittest.skipUnless(SHARDS.exists(), "a package's source without .github")
class Parallel(unittest.TestCase):
    """test-shards.py run --parallel: each module in a process of its own, side by side."""

    @classmethod
    def setUpClass(cls):
        spec = importlib.util.spec_from_file_location("test_shards", SHARDS)
        cls.shards = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.shards)

    def suite(self, **modules):
        """A suite of its own, in a folder of its own: each module's text."""
        start = pathlib.Path(tempfile.mkdtemp(prefix="shards-"))
        self.addCleanup(shutil.rmtree, start)
        for name, text in modules.items():
            (start / f"{name}.py").write_text(textwrap.dedent(text))
        return str(start)

    def run_them(self, start, modules, jobs=2, alone=()):
        out = io.StringIO()
        with mock.patch.dict(self.shards.ALONE, {self.shards.alone_name(start, m): "a test" for m in alone}), \
                mock.patch.dict(os.environ, {"GITHUB_ACTIONS": ""}):
            ok = self.shards.run_parallel(start, modules, jobs, 2, out=out)
        return ok, out.getvalue()

    PASS = """
        import unittest
        class T(unittest.TestCase):
            def test_one(self): print("one of {name}")
            def test_two(self): pass
        """

    def test_every_module_runs_and_its_output_stays_together(self):
        start = self.suite(a=self.PASS.replace("{name}", "a"), b=self.PASS.replace("{name}", "b"),
                              c=self.PASS.replace("{name}", "c"))
        ok, out = self.run_them(start, {"a": 2, "b": 2, "c": 2})
        self.assertTrue(ok, out)
        for m in "abc":
            block = re.search(rf"(?s)===== {m}: ok, 2 tests in \d+ s\n(.*?)===== end of {m}\n", out)
            self.assertIsNotNone(block, out)
            self.assertIn(f"one of {m}", block[1])
            self.assertNotRegex(block[1], f"one of [^{m}]")
            self.assertIn("Ran 2 tests", block[1])
        self.assertIn("3 modules, 6 tests, 2 at a time:", out)

    def test_a_module_that_fails_fails_the_run(self):
        for text in ("import unittest\nclass T(unittest.TestCase):\n    def test_x(self): self.fail('no')\n",
                     "import nothing_by_this_name\n",
                     "import unittest\nclass T(unittest.TestCase):\n    def test_x(self): raise SystemExit(3)\n",
                     "import os\nos._exit(0)\n"):
            with self.subTest(text=text):
                start = self.suite(a=self.PASS, bad=text)
                ok, out = self.run_them(start, {"a": 2, "bad": 1})
                self.assertFalse(ok, out)
                self.assertRegex(out, r"===== bad: FAILED \(")
                self.assertIn("===== a: ok", out)

    def test_a_class_skipped_whole_passes(self):
        # unittest counts a class whose setUpClass skips as one skip and none run: the module's
        # verdict is unittest's own, not a count of its tests
        start = self.suite(whole="""
            import unittest
            class T(unittest.TestCase):
                @classmethod
                def setUpClass(cls): raise unittest.SkipTest("not here")
                def test_one(self): pass
                def test_two(self): pass
            """, part="""
            import unittest
            class T(unittest.TestCase):
                def test_one(self): pass
                @unittest.skip("not here")
                def test_two(self): pass
            class U(unittest.TestCase):
                @classmethod
                def setUpClass(cls): raise unittest.SkipTest("not here")
                def test_three(self): pass
            """, skipped="""
            import unittest
            raise unittest.SkipTest("the whole module")
            """)
        ok, out = self.run_them(start, {"whole": 2, "part": 3, "skipped": 1})
        self.assertTrue(ok, out)
        for m in ("whole", "part", "skipped"):
            self.assertIn(f"===== {m}: ok,", out)

    def test_what_a_module_says_as_python_exits_doesnt_fail_it(self):
        # Python's own last words (an unclosed file's ResourceWarning) come after unittest's
        start = self.suite(a=self.PASS, late="""
            import atexit, sys, unittest
            atexit.register(lambda: print("sys:1: ResourceWarning: unclosed file", file=sys.stderr))
            class T(unittest.TestCase):
                def test_one(self): pass
            """)
        ok, out = self.run_them(start, {"a": 2, "late": 1})
        self.assertTrue(ok, out)
        self.assertIn("===== late: ok,", out)

    def test_a_module_cant_say_it_passed_itself(self):
        # The verdict isn't in its output, where a test could print one, but in a file of the run's
        for forged in ("test-shards module: 5 run, 0 skipped", "Ran 5 tests in 0.1s\n\nOK"):
            with self.subTest(forged):
                start = self.suite(a=self.PASS, forger=f"""
                    import os, sys
                    print({forged!r}, flush=True)
                    os._exit(0)
                    """)
                ok, out = self.run_them(start, {"a": 2, "forger": 5})
                self.assertFalse(ok, out)
                self.assertIn("forger: FAILED (it ended before its tests did)", out)

    def test_a_module_that_ran_nothing_fails(self):
        start = self.suite(empty="import unittest\n")
        ok, out = self.run_them(start, {"empty": 1})
        self.assertFalse(ok)
        self.assertIn("empty: FAILED (ran nothing)", out)

    def test_a_module_in_alone_runs_with_nothing_beside_it(self):
        marks = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, marks)
        busy = f"""
            import os, pathlib, time, unittest
            class T(unittest.TestCase):
                def test_busy(self):
                    mark = pathlib.Path({str(marks)!r}, str(os.getpid()))
                    mark.touch()
                    time.sleep(1)
                    mark.unlink()
            """
        lonely = f"""
            import os, unittest
            class T(unittest.TestCase):
                def test_alone(self):
                    self.assertEqual(os.listdir({str(marks)!r}), [])
            """
        start = self.suite(b1=busy, b2=busy, b3=busy, lonely=lonely)
        ok, out = self.run_them(start, {"lonely": 1, "b1": 1, "b2": 1, "b3": 1}, jobs=4, alone=["lonely"])
        self.assertTrue(ok, out)
        self.assertLess(out.index("===== b3:"), out.index("===== lonely:"))
        self.assertIn(", then 1 alone:", out)

    def test_on_github_a_passing_module_is_a_group_and_a_failing_one_an_error(self):
        start = self.suite(a=self.PASS, bad="import nothing_by_this_name\n")
        out = io.StringIO()
        with mock.patch.dict(os.environ, {"GITHUB_ACTIONS": "true"}):
            self.assertFalse(self.shards.run_parallel(start, {"a": 2, "bad": 1}, 2, 1, out=out))
        self.assertRegex(out.getvalue(), r"::group::a: ok, 2 tests in \d+ s\n")
        self.assertRegex(out.getvalue(), r"::error::bad: FAILED")

    def test_the_command_line(self):
        def run(*args):
            return subprocess.run([sys.executable, "-B", str(SHARDS), *args], capture_output=True, text=True,
                                  cwd=ROOT, check=False)
        for bad in ("--parallel=0", "--parallel=x", "--parallell", "-j"):
            with self.subTest(bad):
                self.assertNotEqual(run("run", "unit-linux", "1/1", bad).returncode, 0)
        start = self.suite(a=self.PASS)
        verdict = pathlib.Path(start, "verdict")
        r = run("module", start, "a", str(verdict), "-v")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("test_one (a.T.test_one)", r.stderr)
        self.assertEqual(verdict.read_text(), "2 0\n")


if __name__ == "__main__":
    unittest.main()
