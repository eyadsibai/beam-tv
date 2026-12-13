"""What CI runs for each event (.github/ci-plan.sh), and that ci.yml's required checks can't
pass because a job was skipped for any other reason."""

import pathlib
import re
import subprocess
import textwrap
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
PLAN = ROOT / ".github" / "ci-plan.sh"
WORKFLOW = ROOT / ".github" / "workflows" / "ci.yml"

ALL, LINUX, CHECKS = ("true", "true"), ("true", "false"), ("false", "false")  # (code, mac)


@unittest.skipUnless(PLAN.exists() and WORKFLOW.exists(), "a package's source without .github")
class Plan(unittest.TestCase):
    def plan(self, event, *changes):
        r = subprocess.run(["bash", str(PLAN), *([event] if event else [])], text=True, capture_output=True,
                           input="".join(f"{c}\n" for c in changes), check=True)
        out = dict(line.split("=") for line in r.stdout.splitlines())
        self.assertEqual(set(out), {"code", "mac"})
        return out["code"], out["mac"]

    def test_events(self):
        self.assertEqual(self.plan("push"), LINUX)
        for event in ("schedule", "workflow_dispatch", "merge_group", None):
            self.assertEqual(self.plan(event), ALL, event)

    def test_documentation_alone(self):
        self.assertEqual(self.plan("pull_request", "M\tdocs/go-redesign.md"), CHECKS)
        self.assertEqual(self.plan("pull_request", "M\tREADME.md", "A\tdocs/new.md"), CHECKS)

    def test_anything_else_gets_everything(self):
        for change in ("M\tcore/internal/cli/cli.go", "M\t.local/bin/beam", "M\t.github/workflows/ci.yml",
                       "M\tdocs/install.md",          # CI runs its commands
                       "M\tskills/beam/SKILL.md",     # tests read it
                       "M\ttests/README.md", "M\tdocs/x.sh", "M\tdocs/md", "D\tREADME.md",
                       "D\tdocs/configuration.md", "T\tREADME.md", 'M\t"docs/caf\\303\\251.md"', "README.md"):
            with self.subTest(change):
                self.assertEqual(self.plan("pull_request", change), ALL)
                self.assertEqual(self.plan("pull_request", "M\tREADME.md", change, "M\tdocs/a.md"), ALL)

    def test_no_changes_listed_gets_everything(self):
        self.assertEqual(self.plan("pull_request"), ALL)


@unittest.skipUnless(WORKFLOW.exists(), "a package's source without .github")
class Required(unittest.TestCase):
    """Branch protection requires test, macos, nix, macos-app and homebrew."""

    @classmethod
    def setUpClass(cls):
        jobs = WORKFLOW.read_text().split("\njobs:\n", 1)[1]
        parts = re.split(r"^  ([a-z][a-z0-9-]*):\n", jobs, flags=re.M)
        cls.jobs = dict(zip(parts[1::2], parts[2::2], strict=True))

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

    def passes(self, job, **results):
        """Whether the job's own script passes with these results, put in as GitHub does."""
        body = self.jobs[job]
        env = dict(re.findall(r"^          ([A-Z]+): (.*)$", body, re.M))
        needs = re.search(r"^    needs: \[(.*)\]$", body, re.M)[1].split(", ")

        def value(m):
            name, _, rest = m[1].removeprefix("needs.").partition(".")
            self.assertIn(name, needs)  # GitHub gives an empty string for a job not in needs
            return results.get(rest.removeprefix("outputs."), "") if rest != "result" else results[name.replace("-", "_")]
        env = {k: re.sub(r"\$\{\{ (\S+) \}\}", value, v) for k, v in env.items()}
        script = textwrap.dedent(body.split("        run: |\n", 1)[1].split("\n\n", 1)[0])
        return subprocess.run(["bash", "-e", "-c", script], env=env, capture_output=True, check=False).returncode == 0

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
        ok = dict(plan="success", macos_unit="success", macos_contract_go="success", mac="true")
        self.assertTrue(self.passes("macos", **ok))
        off = dict(ok, macos_unit="skipped", macos_contract_go="skipped", mac="false")
        self.assertTrue(self.passes("macos", **off))
        for job in ("plan", "macos_unit", "macos_contract_go"):
            for result in ("failure", "cancelled", "skipped"):
                with self.subTest(job=job, result=result):
                    self.assertFalse(self.passes("macos", **dict(ok, **{job: result})))
        self.assertFalse(self.passes("macos", **dict(ok, mac="")))
        self.assertFalse(self.passes("macos", **dict(off, mac="")))


if __name__ == "__main__":
    unittest.main()
