package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// shellBox is a sandbox with bash, and nothing read or refused yet. Each run of a config that
// has $RAN in it adds a letter to the file runs names.
func shellBox(t *testing.T) (ran string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := sandbox(t)
	asIs.was, startEnv, refused = nil, nil, map[[3]string]error{}
	t.Cleanup(func() { asIs.was, startEnv = nil, nil })
	ran = filepath.Join(dir, "ran")
	t.Setenv("RAN", ran)
	t.Setenv("BASH_ENV", filepath.Join(dir, "env"))
	write(t, filepath.Join(dir, "env"), "printf B >> "+ran+"\n")
	return ran
}

const runs = "printf R >> \"$RAN\"\n" // a command in a config

// TestAChangeBesideShellCode: key A is set to "2", or with to "" dropped. Where the config must
// stay as it was, why is what the refusal says.
func TestAChangeBesideShellCode(t *testing.T) {
	for _, c := range []struct{ name, from, to, after, why string }{
		{"a command", runs + "A=1\n", "2", runs + "A=2\n", ""},
		{"an if elsewhere", runs + "if true; then\n  B=1\nfi\nA=1\n", "2", runs + "if true; then\n  B=1\nfi\nA=2\n", ""},
		{"added after an if", "if true; then\n  B=1\nfi", "2", "if true; then\n  B=1\nfi\nA=2\n", ""},
		{"in a branch that's taken", "if true; then\n  A=1\nfi\n", "2", "if true; then\nA=2\nfi\n", ""},
		{"in one that isn't", runs + "if false; then\n  A=1\nfi\n", "2", "", "line 3 would still decide A"},
		{"an example in one that isn't", "if false; then\n  # A=1\n  B=1\nfi\n", "2", "", "line 2 would still decide A"},
		{"set again after it", "A=1\n[ -f / ] || A=3\ntrue && A=3\n", "2", "", "line 3 would still decide A"},
		{"the only one in a branch", runs + "if true; then\nA=1\nelse\nB=1\nfi\n", "", "", "line 3 can't go from the shell code around it"},
		{"one of two in a branch", "if true; then\nA=1\nB=1\nfi\n", "", "if true; then\nB=1\nfi\n", ""},
		{"said already, where it isn't run", "A=1\nif false; then\nA=2\nfi\n", "2", "", "line 3 can't go from the shell code around it"},
		{"dropped, and set elsewhere", "A=1\nif true; then A=2; fi\n", "", "", "line 2 would still decide A"},
		{"another that goes with it, empty as it was", "A=1\nif [ $A = 1 ]; then BEAM_X=; fi\n", "2", "", "line 1 also decides BEAM_X"},
		{"said already, but only there", "if false; then\nA=2\nfi\n", "2", "", "line 2 would still decide A"},
		{"said already, and it is", "A=2\ntrue\n", "2", "A=2\ntrue\n", ""},
		{"another hangs on it", "A=1\n[ $A = 1 ] && BEAM_X=1 || BEAM_X=2\n", "2", "", "line 1 also decides BEAM_X"},
		{"another is gone without it", "A=1\nif [ $A = 1 ]; then BEAM_X=1; fi\n", "2", "", "line 1 also decides BEAM_X"},
		{"a token that differs", "A=1\nTOKEN=$RANDOM$RANDOM$(echo x)\n", "2", "A=2\nTOKEN=$RANDOM$RANDOM$(echo x)\n", ""},
		{"set by a command", runs + "A=$(echo 1)\n", "2", "", "line 2 sets this in a way only a shell reads"},
		{"two on its line", runs + "A=1; B=1\n", "2", "", "line 2 sets this in a way only a shell reads"},
		{"Windows line ends", "# a\r\nA=1\r\nB=\"c d\"\r\n", "2", "# a\nA=2\nB=\"c d\"\n", ""},
		{"Windows line ends, dropped", "A=1\r\nBEAM_B=1\r\n", "", "BEAM_B=1\n", ""},
		{"and an empty line, which stops bash", "A=1\r\n\r\n", "2", "", "line 2 stops bash"},
		{"and shell code", "A=1\r\ntrue || x\r\n", "2", "", "line 2 is shell code, with line ends that aren't Unix's"},
		{"a line that stops bash", "A=1\nfalse\nB=$(x)\n", "2", "", "bash can't read it as it is"},
		{"an unset variable", "A=1\nB=$NOWHERE; C=1\n", "2", "", "line 2 stops bash"},
		{"stopped by the change", "A=1\nB=$A\n" + runs + "[ $A = 1 ]\n", "2", "", "line 1 would stop bash after the change"},
		{"a form feed", "A=1\n# x\fA=3\n", "2", "A=2\n# x\fA=3\n", ""},
		{"no file 3, and output", "A=1\necho x >&3 || echo hello; echo there >&2\n", "2", "A=2\necho x >&3 || echo hello; echo there >&2\n", ""},
		// What would run differently isn't even tried: $RAN would have more in it
		{"in a quote", "B='\nA=1\n'\n", "2", "", "line 2 is part of a longer shell command"},
		{"closing a quote", "B=\"\nA=1\" # \"; printf X >> $RAN; \"\n\"\n", "2", "", "line 2 sets this in a way only a shell reads"},
		{"opening a quote", "A=\"\nprintf X >> $RAN\n\"\n", "2", "", "line 1 sets this in a way only a shell reads"},
		{"after a line that goes on", "true \\\nA=1\nprintf x >/dev/null\n", "", "", "line 2 is part of a longer shell command"},
		{"after one that goes on, added", "true x \\\n", "2", "", "line 1 is part of a longer shell command"},
		{"after &&", "false &&\nA=1\nprintf x >/dev/null\n", "", "", "line 2 is part of a longer shell command"},
		{"in a heredoc", "cat >/dev/null <<E\nA=1\nE\n", "2", "", "line 2 is part of a longer shell command"},
		{"added to a heredoc with no end", "cat >/dev/null <<E\nx\n", "2", "", "line 2 is part of a longer shell command"},
		{"after a }", "}\nprintf X >> $RAN\nf() {\nA=1\n", "2", "", "line 4 is part of a longer shell command"},
		{"a quote with no end", "A=1\nB='x\n", "2", "", "line 1 is part of a longer shell command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran := shellBox(t)
			write(t, ConfigFile(), c.from)
			err := changeSettings(func(ch *change) error {
				if c.to == "" {
					return ch.remove("A", "")
				}
				return ch.save("A", c.to)
			})
			want := c.after
			if c.why != "" {
				want = c.from
				var unsafe Unsafe
				if !errors.As(err, &unsafe) || unsafe.Why != c.why && unsafe.Why != c.why+"; edit it there" {
					t.Errorf("said %v, want %q", err, c.why)
				}
			} else if err != nil {
				t.Error(err)
			}
			if got := read(t, ConfigFile()); got != want {
				t.Errorf("left %q, want %q", got, want)
			}
			if got := read(t, ran); strings.Trim(got, "R") != "" || len(got) > 2 {
				t.Errorf("ran %q", got) // once as it is and once changed, and never BASH_ENV
			}
			if left, _ := filepath.Glob(filepath.Join(ConfigDir(), ".*")); left != nil {
				t.Errorf("left %q behind", left)
			}
		})
	}
}

// TestAChangeOverWhatWasLearned: the learned file, read first, doesn't decide whether the
// config's own line is gone, or set.
func TestAChangeOverWhatWasLearned(t *testing.T) {
	shellBox(t)
	write(t, LearnedFile(), "A=2\n")
	write(t, ConfigFile(), "true\nA=1\n")
	if err := changeSettings(func(ch *change) error { return ch.remove("A", "") }); err != nil || read(t, ConfigFile()) != "true\n" {
		t.Errorf("dropped: %v, left %q", err, read(t, ConfigFile()))
	}
	const odd = "if false; then\nA=1\nfi\n"
	write(t, ConfigFile(), odd)
	var unsafe Unsafe
	if err := changeSettings(func(ch *change) error { return ch.save("A", "2") }); !errors.As(err, &unsafe) || read(t, ConfigFile()) != odd {
		t.Errorf("set where it isn't run: %v, left %q", err, read(t, ConfigFile()))
	}
}

// TestRemovingWhatWasLearned: only the value it must have.
func TestRemovingWhatWasLearned(t *testing.T) {
	shellBox(t)
	for only, left := range map[string]string{"": "\n", "other": "A=1\n", "1": "\n"} {
		write(t, LearnedFile(), "A=1\n")
		if err := changeSettings(func(c *change) error { return c.remove("A", only) }); err != nil || read(t, LearnedFile()) != left {
			t.Errorf("%q: %v, left %q", only, err, read(t, LearnedFile()))
		}
	}
}

// TestTheConfigIsRunOnceMore: a change after ReadAsBash runs the config once more, and a
// refused one isn't tried again in the same run.
func TestTheConfigIsRunOnceMore(t *testing.T) {
	ran := shellBox(t)
	const tv = "BEAM_TV_a='lg 192.0.2.1'\n"
	write(t, ConfigFile(), runs+"H=$(echo 192.0.2.9)\necho hello\nunset BEAM_GONE\nTOLD=$(printenv H)\n"+tv)
	t.Setenv("BEAM_GONE", "1")
	var out, errs bytes.Buffer
	if !ReadAsBash(&out, &errs) || out.String() != "hello\n" || errs.Len() != 0 || os.Getenv("H") != "192.0.2.9" {
		t.Fatalf("out %q, errs %q, H=%q", &out, &errs, os.Getenv("H"))
	}
	if _, there := os.LookupEnv("BEAM_GONE"); there || os.Getenv("TOLD") != "192.0.2.9" {
		t.Errorf("BEAM_GONE is there: %v; a command was told %q", there, os.Getenv("TOLD"))
	}
	if v, there := os.LookupEnv("LEARNED"); there { // bash's own, or the bash beam's
		t.Errorf("LEARNED=%q", v)
	}
	if _, err := UseTV("a"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ran); got != "RR" {
		t.Errorf("ran %q", got)
	}
	// What bash is known to have, and what isn't in the file, need no run
	if ReadAsBash(&out, &errs); read(t, ran) != "RRR" {
		t.Errorf("ran %q", read(t, ran))
	}
	if err := changeSettings(func(c *change) error {
		return errors.Join(c.save("BEAM_TV", "a"), c.remove("BEAM_NONE", ""))
	}); err != nil || read(t, ran) != "RRR" {
		t.Errorf("%v, ran %q", err, read(t, ran))
	}
	os.Unsetenv("H")
	os.Unsetenv("TOLD")
	asIs.was = nil

	odd := runs + "if false; then\n" + tv + "fi\n"
	write(t, ConfigFile(), odd)
	os.Remove(ran)
	for range 3 {
		var unsafe Unsafe
		if err := SaveTVConf("lg", "192.0.2.2", ""); !errors.As(err, &unsafe) {
			t.Errorf("SaveTVConf: %v", err)
		}
	}
	if got := read(t, ran); got != "RR" || read(t, ConfigFile()) != odd {
		t.Errorf("ran %q; the config is now %q", got, read(t, ConfigFile()))
	}
}

// TestAConfigThatChangesMeanwhile: an editor doesn't take Beam's lock.
func TestAConfigThatChangesMeanwhile(t *testing.T) {
	shellBox(t)
	for _, text := range []string{
		"A=1\nif [ -f \"$RAN\" ]; then printf 'A=9\\n' > \"$CONF\"; fi\ntouch \"$RAN\"\n", // as bash reads the new one
	} {
		write(t, ConfigFile(), text)
		err := saveSetting("A", "2")
		if err == nil || !strings.HasSuffix(err.Error(), "something else changed it meanwhile; try again") {
			t.Errorf("said %v", err)
		}
		if got := read(t, ConfigFile()); got != "A=9\n" {
			t.Errorf("left %q", got)
		}
	}
}

// TestCodeThatClosesABrace: bash shows what it makes of the config as a function's body. One that
// ends that body isn't given to it, or what follows would run.
func TestCodeThatClosesABrace(t *testing.T) {
	ran := shellBox(t)
	write(t, ConfigFile(), "A=1\n}\nprintf R >> '"+ran+"'\n{\n") // by its name: bash has no $RAN there
	if err := saveSetting("A", "2"); err == nil {
		t.Error("changed")
	}
	if got := read(t, ran); got != "" {
		t.Errorf("ran %q", got)
	}
}

// TestWhatWasLearnedMeanwhile: what ReadAsBash read counts only while both files are as they were.
func TestWhatWasLearnedMeanwhile(t *testing.T) {
	shellBox(t)
	write(t, ConfigFile(), "A=$(echo 1)\nB=1\n")
	if !ReadAsBash(io.Discard, io.Discard) {
		t.Fatal("not read")
	}
	write(t, LearnedFile(), "BEAM_NEW=1\n")
	if err := saveSetting("B", "2"); err != nil || read(t, ConfigFile()) != "A=$(echo 1)\nB=2\n" {
		t.Errorf("%v, left %q", err, read(t, ConfigFile()))
	}
	os.Unsetenv("A")
	os.Unsetenv("B")
}

// TestBothFilesOrNeither: a TV forgotten is in the config and the learned file.
func TestBothFilesOrNeither(t *testing.T) {
	shellBox(t)
	const conf, learned = "BEAM_TV_a='lg 192.0.2.1'\nBEAM_TV=a\n", "if true; then\nBEAM_TV_a='lg 192.0.2.1'\nfi\n"
	write(t, ConfigFile(), conf)
	write(t, LearnedFile(), learned)
	write(t, filepath.Join(KeysDir(), "a.lg-client-key"), "k")
	if _, err := ForgetTV("a"); err == nil {
		t.Error("forgot it")
	}
	if c, l := read(t, ConfigFile()), read(t, LearnedFile()); c != conf || l != learned || read(t, filepath.Join(KeysDir(), "a.lg-client-key")) != "k" {
		t.Errorf("left %q and %q", c, l)
	}
}

func TestALearnedFileThatStopsBash(t *testing.T) {
	shellBox(t)
	write(t, LearnedFile(), "B=1\nC=$NOWHERE\n")
	write(t, ConfigFile(), "A=1\ntrue\n")
	if err := saveSetting("A", "2"); err == nil || !strings.HasSuffix(err.Error(), "bash can't read it as it is") {
		t.Errorf("said %v", err)
	}
}

func TestAConfigThatTakesTooLong(t *testing.T) {
	shellBox(t)
	was := patience
	patience = 300 * time.Millisecond
	t.Cleanup(func() { patience = was })
	const text = "A=1\nsleep 30 &\nsleep 30\n"
	write(t, ConfigFile(), text)
	start := time.Now()
	if err := saveSetting("A", "2"); err == nil || read(t, ConfigFile()) != text {
		t.Errorf("said %v, left %q", err, read(t, ConfigFile()))
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}

func TestASignalIsCaughtUnlessIgnored(t *testing.T) {
	for _, ignored := range []bool{false, true} { // in this order: Ignore stays
		if ignored {
			signal.Ignore(syscall.SIGHUP)
		}
		_, stop, caught := untilSignal()
		if signal.Ignored(syscall.SIGHUP) != ignored {
			t.Fatalf("ignored %v: it changed that", ignored)
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
		if err := caught(true); (err == nil) != ignored {
			t.Errorf("ignored %v: %v", ignored, err)
		}
		stop()
	}
}

func TestUnset(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "# A=0\nA=1\nB=2\nexport A=3")
	drop := func(c *change) error { return c.remove("A", "") }
	if err := changeSettings(drop); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ConfigFile()); got != "# A=0\nB=2\n" {
		t.Errorf("%q", got)
	}
	write(t, ConfigFile(), "B=2") // nothing to drop: not a byte changes
	if err := changeSettings(drop); err != nil || read(t, ConfigFile()) != "B=2" {
		t.Errorf("%v, %q", err, read(t, ConfigFile()))
	}
}
