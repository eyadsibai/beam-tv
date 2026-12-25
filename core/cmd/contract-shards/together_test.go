package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fakeGo puts a go in PATH that lists these packages and caster tests, and notes what it's told to
// test. Each call has a file of its own: they run at once, and a Mac's sh would mix long lines in one.
// A call whose arguments have $FAIL_ON fails with 7.
func fakeGo(t *testing.T, packages, tests []string) (calls func() []string) {
	t.Helper()
	dir := t.TempDir()
	tool := func(name string) string {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, lines := range map[string][]string{"packages": packages, "tests": tests} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!" + tool("sh") + "\ncase \"$*\" in\n" +
		"'list ./internal/contract/...') " + tool("grep") + " -E 'internal/contract(/|$)' '" + dir + "/packages' ;;\n" +
		"'list ./...') " + tool("cat") + " '" + dir + "/packages' ;;\n" +
		"*' -list . '*) " + tool("cat") + " '" + dir + "/tests' ;;\n" +
		"test*) printf '%s\\n' \"$*\" > '" + dir + "'/call.$$\n" +
		"  echo \"begin $2\"; echo \"end $2\"\n" +
		"  case \"$*\" in *\"${FAIL_ON:-nothing at all}\"*) exit 7 ;; esac ;;\n" +
		"*) exit 9 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1")
	t.Setenv("RIMOKON_TEST_OWN_NETWORK", "1")
	return func() []string {
		var lines []string
		notes, _ := filepath.Glob(filepath.Join(dir, "call.*"))
		for _, note := range notes {
			said, err := os.ReadFile(note)
			if err != nil {
				t.Fatal(err)
			}
			os.Remove(note)
			lines = append(lines, strings.TrimSpace(string(said)))
		}
		slices.Sort(lines)
		return lines
	}
}

func shardTests() []string {
	var names []string
	for _, timing := range casterTimings {
		names = append(names, timing.name)
	}
	return append(names, "TestACompletelyNewContract", "FuzzNewContract", "ExampleNewContract")
}

// split is the calls that test all of a package list, and those that test part of the caster: the
// flags of each, the packages, and how often each of the caster's tests is run.
func split(t *testing.T, calls []string) (flags, packages []string, ran map[string]int) {
	t.Helper()
	ran = map[string]int{}
	part := regexp.MustCompile(`^(.*) -run (\S+) ` + casterPackage + `$`)
	for _, call := range calls {
		if m := part.FindStringSubmatch(call); m != nil {
			flags = append(flags, m[1])
			for _, name := range shardTests() {
				if regexp.MustCompile(m[2]).MatchString(name) {
					ran[name]++
				}
			}
			continue
		}
		at := strings.Index(call, " github.com/")
		if at < 0 {
			t.Fatalf("it tests no package: %s", call)
		}
		flags, packages = append(flags, call[:at]), append(packages, strings.Fields(call[at:])...)
	}
	return flags, packages, ran
}

func everyCasterTestOnce(t *testing.T, ran map[string]int) {
	t.Helper()
	for _, name := range shardTests() {
		if ran[name] != 1 {
			t.Errorf("%s ran %d times", name, ran[name])
		}
	}
}

// The shard caster is both halves at once.
func TestCasterShardRunsBothHalves(t *testing.T) {
	calls := fakeGo(t, []string{rootPackage, casterPackage}, shardTests())
	t.Setenv("RIMOKON_BIN", "/fixture/beam")
	for mode, want := range map[string]string{"normal": "test -count=1 -v", "loopback": "test -count=1 -v -timeout 40m"} {
		t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", map[string]string{"loopback": "1"}[mode])
		if err := run([]string{"linux", "run", mode, "caster"}); err != nil {
			t.Fatal(err)
		}
		flags, packages, ran := split(t, calls())
		if !slices.Equal(flags, []string{want, want}) || len(packages) != 0 {
			t.Errorf("%s: %q, and packages %v", mode, flags, packages)
		}
		everyCasterTestOnce(t, ran)
	}
}

// The race run's two shards are every package of the module once, the caster's as its two halves.
func TestRaceShardsRunEverythingOnce(t *testing.T) {
	const module = "github.com/eyadsibai/rimokon/core/"
	all := []string{module + "cmd/rimokon", rootPackage, casterPackage, rootPackage + "/lg", rootPackage + "/new", rootPackage + "ual", module + "internal/caster", module + "new"}
	calls := fakeGo(t, all, shardTests())
	t.Setenv("RIMOKON_BIN", "") // it tests what it builds
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
	var tested []string
	for shard, commands := range map[string]int{"contracts": 3, "rest": 1} {
		if err := run([]string{"linux", "run", "race", shard}); err != nil {
			t.Fatal(err)
		}
		flags, packages, ran := split(t, calls())
		if len(flags) != commands {
			t.Errorf("%s: %d commands, want %d", shard, len(flags), commands)
		}
		for _, f := range flags {
			if !strings.HasPrefix(f, "test -timeout 25m -race -count=1") || strings.Contains(f, "-run") {
				t.Errorf("%s: flags %q", shard, f)
			}
		}
		if shard == "contracts" {
			everyCasterTestOnce(t, ran)
			packages = append(packages, casterPackage)
		}
		tested = append(tested, packages...)
	}
	slices.Sort(all)
	slices.Sort(tested)
	if !slices.Equal(all, tested) {
		t.Errorf("tested\n%v\nof\n%v", tested, all)
	}
}

// The slowest packages of rest are started first, and the others stay in their order.
func TestRaceRestStartsTheSlowestFirst(t *testing.T) {
	for _, name := range slowest {
		if st, err := os.Stat(filepath.Join("..", "..", name)); err != nil || !st.IsDir() {
			t.Errorf("no package %s", name)
		}
	}
	calls := fakeGo(t, []string{modulePath + "cmd/rimokon", rootPackage, casterPackage, modulePath + "internal/apps", modulePath + "internal/caster", modulePath + "internal/message", modulePath + "internal/web"}, shardTests())
	t.Setenv("RIMOKON_BIN", "")
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
	if err := run([]string{"linux", "run", "race", "rest"}); err != nil {
		t.Fatal(err)
	}
	_, packages, _ := split(t, calls())
	want := []string{"internal/message", "internal/caster", "cmd/rimokon", "internal/apps", "internal/web"}
	for i := range want {
		want[i] = modulePath + want[i]
	}
	if !slices.Equal(packages, want) {
		t.Errorf("started\n%v, want\n%v", packages, want)
	}
}

// One that fails fails the shard, whichever it is, and the others still run to their end.
func TestShardsSideBySideReportAFailure(t *testing.T) {
	calls := fakeGo(t, []string{rootPackage, casterPackage}, shardTests())
	t.Setenv("RIMOKON_BIN", "")
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "")
	for _, on := range []string{casterTimings[0].name, casterTimings[1].name, rootPackage + "$"} {
		on, _ = strings.CutSuffix(on, "$")
		if on == rootPackage {
			on = "-p "
		}
		t.Setenv("FAIL_ON", on)
		var failed *exec.ExitError
		if err := run([]string{"linux", "run", "race", "contracts"}); !errors.As(err, &failed) || failed.ExitCode() != 7 {
			t.Errorf("failing on %s: %v", on, err)
		}
		if n := len(calls()); n != 3 {
			t.Errorf("failing on %s: %d ran, want 3", on, n)
		}
	}
}

// What runs side by side is shown one after another, not line by line in between.
func TestShardsSideBySideKeepTheirOutputApart(t *testing.T) {
	fakeGo(t, nil, nil)
	out := captureStdout(t, func() {
		if err := sideBySide([][]string{{"test", "one"}, {"test", "two"}, {"test", "three"}}); err != nil {
			t.Error(err)
		}
	})
	for _, name := range []string{"one", "two", "three"} {
		if want := fmt.Sprintf("begin %s\nend %s\n", name, name); !strings.Contains(out, want) {
			t.Errorf("%q isn't whole in\n%s", want, out)
		}
	}
}

func captureStdout(t *testing.T, do func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	was := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = was }()
	do()
	said, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(said)
}

func TestShardsRefuseAnotherModesShard(t *testing.T) {
	calls := fakeGo(t, []string{rootPackage, casterPackage}, shardTests())
	t.Setenv("RIMOKON_BIN", "/fixture/beam")
	for _, args := range [][]string{{"normal", "contracts"}, {"normal", "rest"}, {"race", "other"}, {"race", "caster"}, {"race", "caster-1"}} {
		if err := run(append([]string{"linux", "run"}, args...)); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "1")
	if err := run([]string{"linux", "run", "race", "rest"}); err == nil || !strings.Contains(err.Error(), "disagrees") {
		t.Errorf("a race run with one address: %v", err)
	}
	if ran := calls(); ran != nil {
		t.Errorf("it still ran %v", ran)
	}
}
