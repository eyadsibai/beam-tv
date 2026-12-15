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

# (code, mac, draft)
ALL, LINUX, CHECKS = ("true", "true", "false"), ("true", "false", "false"), ("false", "false", "false")
DRAFT, DRAFT_CHECKS = ("true", "false", "true"), ("false", "false", "true")
# A draft's macos goes by another name, so it isn't the required check. (A name is worked out only
# for a job that runs: a skipped one shows the expression itself.)
DRAFT_MACOS_NAME = "${{ github.event.pull_request.draft && 'macos (runs once this is ready for review)' || 'macos' }}"


@unittest.skipUnless(PLAN.exists() and WORKFLOW.exists(), "a package's source without .github")
class Plan(unittest.TestCase):
    def plan(self, event, *changes, base="main", draft=None):
        """Each change is "STATUS<tab>file", a plain file's, or a whole raw line."""
        modes = {"M": ":100644 100644 1a2b 3c4d", "A": ":000000 100644 0000 3c4d", "D": ":100644 000000 1a2b 0000",
                 "T": ":100644 120000 1a2b 3c4d"}
        lines = [c if c[1:2] != "\t" else f"{modes[c[0]]} {c}" for c in changes]
        args = ([event, base] if event else []) + ([] if draft is None else [draft])
        r = subprocess.run(["bash", str(PLAN), *args], text=True, capture_output=True,
                           input="".join(f"{line}\n" for line in lines), check=True)
        out = dict(line.split("=") for line in r.stdout.splitlines())
        self.assertEqual(set(out), {"code", "mac", "draft"})
        return out["code"], out["mac"], out["draft"]

    def test_events(self):
        self.assertEqual(self.plan("push"), LINUX)
        for event in ("schedule", "workflow_dispatch", "merge_group", None):
            self.assertEqual(self.plan(event), ALL, event)

    def test_documentation_alone(self):
        self.assertEqual(self.plan("pull_request", "M\tdocs/go-redesign.md"), CHECKS)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", "A\tdocs/new.md"), CHECKS)

    def test_a_draft_gets_no_macs(self):
        for change, base in (("M\t.local/bin/beam", "main"), ("M\tdocs/install.md", "main"), ("M\tREADME.md", "other")):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change, base=base, draft="true"), DRAFT)
                self.assertEqual(self.plan("pull_request", change, base=base, draft="false"),
                                 LINUX if base == "main" else ALL)
        self.assertEqual(self.plan("pull_request", draft="true"), DRAFT)
        self.assertEqual(self.plan("pull_request", "M\tmacos/Package.swift", draft="true"), DRAFT)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", draft="true"), DRAFT_CHECKS)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", draft="false"), CHECKS)

    def test_a_draft_state_it_doesnt_know_is_none(self):
        for draft in ("", "True", "null", "1", "draft"):
            self.assertEqual(self.plan("pull_request", "M\t.local/bin/beam", draft=draft), LINUX, draft)
            self.assertEqual(self.plan("pull_request", "M\tmacos/Package.swift", draft=draft), ALL, draft)

    def test_what_is_macos_own_gets_the_macs(self):
        for change in ("M\tmacos/Sources/Beam/Shell.swift", "A\tmacos/README.md", "D\tmacos/test-shell.sh",
                       "M\tpackaging/homebrew/beam.rb", "M\tcore/internal/shared/term/term_darwin.go",
                       "A\tcore/internal/contract/cec/offlinux_darwin_test.go", "M\t.github/workflows/ci.yml",
                       "M\tdocs/macOS.sh", "M\tapps/Panel.swift",
                       ':100644 100644 1a2b 3c4d M\t"docs/caf\\303\\251.md"', "README.md", ""):  # not known
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), ALL)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tcore/go.mod"), ALL)
        # A document about it is still only a document
        self.assertEqual(self.plan("pull_request", "M\tdocs/macos.md"), CHECKS)

    def test_only_a_pull_request_is_a_draft(self):
        self.assertEqual(self.plan("push", draft="true"), LINUX)
        for event in ("schedule", "workflow_dispatch", "merge_group"):
            self.assertEqual(self.plan(event, draft="true"), ALL, event)

    def test_documentation_into_another_branch_gets_everything(self):
        # That branch's own changes would come with it, and its checks would count for main
        for base in ("go-beam-2e", "master", "main2", ""):
            self.assertEqual(self.plan("pull_request", "M\tdocs/go-redesign.md", base=base), ALL, base)

    def test_anything_else_gets_linux(self):
        for change in ("M\tcore/internal/cli/cli.go", "M\t.local/bin/beam", "M\t.github/ci-plan.sh",
                       "M\tflake.nix", "M\tinstall.sh", "M\trequirements-dev.txt", "M\tLICENSE",
                       "M\tdocs/install.md",          # CI runs its commands
                       "M\tskills/beam/SKILL.md",     # tests read it
                       "M\ttests/README.md", "M\tdocs/x.sh", "M\tdocs/md", "D\tREADME.md",
                       "D\tdocs/configuration.md", "T\tREADME.md",
                       ":000000 120000 0000 3c4d A\tdocs/link.md",       # a symlink
                       ":000000 160000 0000 3c4d A\tdocs/module.md",     # a submodule
                       ":100644 100755 1a2b 3c4d M\tREADME.md",          # a program
                       ":100755 100644 1a2b 3c4d M\tREADME.md"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), LINUX)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tdocs/a.md"), LINUX)

    def test_no_changes_listed_gets_everything(self):
        self.assertEqual(self.plan("pull_request"), ALL)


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

    def test_jobs_are_skipped_only_by_the_plan(self):
        want = {"plan": None, "checks": None, "test": "always()", "macos": "always()"}
        for name, body in self.jobs.items():
            out = "mac" if name.startswith("macos-") or name == "homebrew" else "code"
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
            self.assertNotRegex(job, r"(?m)^    (name|continue-on-error|strategy):", name)

    def test_a_drafts_macos_goes_by_another_name(self):
        # A draft's skipped macos would count as passed after it's marked ready, until the new run's
        # Macs are done (half an hour): under another name, the required macos waits for that run
        self.assertIn("\n    name: " + DRAFT_MACOS_NAME + "\n", self.jobs["macos"])
        self.assertIn("&& 'macos (runs once this is ready for review)' || 'macos' }}", DRAFT_MACOS_NAME)

    def test_plan_gets_the_event(self):
        job = self.jobs["plan"]
        self.assertEqual(re.findall(r"^      (\w+): (.*)$", job.split("    steps:\n")[0], re.M),
                         [("code", "${{ steps.plan.outputs.code }}"), ("mac", "${{ steps.plan.outputs.mac }}"),
                          ("draft", "${{ steps.plan.outputs.draft }}")])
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
        said = {p: (0, f"code={p[0]}\nmac={p[1]}\ndraft={p[2]}\n") for p in (ALL, LINUX, CHECKS, DRAFT)}
        docs = lambda write, git: write("docs/new.md", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", docs), said[CHECKS])
        self.assertEqual(self.planned("pull_request", docs, base="other"), said[ALL])
        self.assertEqual(self.planned("pull_request", lambda write, git: write("code.sh", "b\n")), said[LINUX])
        self.assertEqual(self.planned("pull_request", lambda write, git: git("mv", "code.sh", "CODE.md")), said[LINUX])
        code = lambda write, git: write("code.sh", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", code, draft="false"), said[LINUX])
        mac = lambda write, git: write("macos/app.swift", "b\n")  # noqa: E731
        self.assertEqual(self.planned("pull_request", mac, draft="false"), said[ALL])
        self.assertEqual(self.planned("pull_request", code, draft="true"), said[DRAFT])
        self.assertEqual(self.planned("push", base=""), said[LINUX])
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
        ok = dict(plan="success", checks="success", unit="success", contract_go="success", code="true")
        self.assertTrue(self.passes("test", **ok))
        docs = dict(ok, unit="skipped", contract_go="skipped", code="false")
        self.assertTrue(self.passes("test", **docs))
        for job in ("plan", "checks", "unit", "contract_go"):
            for result in ("failure", "cancelled", "skipped"):
                with self.subTest(job=job, result=result):
                    self.assertFalse(self.passes("test", **dict(ok, **{job: result})))
                    if (job, result) not in (("unit", "skipped"), ("contract_go", "skipped")):
                        self.assertFalse(self.passes("test", **dict(docs, **{job: result})))
        self.assertFalse(self.passes("test", **dict(ok, code="")))
        self.assertFalse(self.passes("test", **dict(docs, code="")))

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

    def test_a_module_that_runs_fewer_tests_than_discover_found_fails(self):
        start = self.suite(a=self.PASS)
        ok, out = self.run_them(start, {"a": 3})
        self.assertFalse(ok)
        self.assertIn("a: FAILED (ran 2 of its 3 tests)", out)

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
        r = run("module", start, "a", "-v")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("test_one (a.T.test_one)", r.stderr)


if __name__ == "__main__":
    unittest.main()
