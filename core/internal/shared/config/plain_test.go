package config

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPlainLine(t *testing.T) {
	for line, uses := range map[string]string{
		"": "", "  \t": "", "# a $(note) `x` 'y": "", "  # x": "",
		"A=1": "", "A=": "", "A=  # note": "", `A="b c"  # note 'x`: "", "\texport  A='b $X c'": "",
		`A=it\'s`: "", `A='it'"'"'s'`: "", `A="a \"b\" \$x \z"`: "", "A=x#y": "", "A=\"é\u00a0\"": "", "A=a\\ b": "",
		"A=$B": "B", "A=\"$B/${C_1}x\"": "B C_1", "BEAM_TV_living_room=\"lg $B.lan\"": "B",
	} {
		key, got, ok := plainLine(line)
		if !ok || strings.Join(got, " ") != uses || (key == "") != (strings.Trim(line, " \t") == "" || strings.Contains(line, "# x") || line[0] == '#') {
			t.Errorf("plainLine(%q) = %q %q %v", line, key, got, ok)
		}
	}
	for _, line := range []string{
		"A=1 B=2", "A=1 b", "A= b", "A=1;B=2", "A=1; ", "A=1&", "A=(1 2)", "A+=1", "A[0]=1", "export A", "export A=1 B", "unset A",
		"if true; then", "  A=1 # x\\\r", "A=1\\", `A="x`, "A='x", `A="x" "y"`, "\ufeffA=1", "A=1\u00a0", "\u00a0A=1", "A=é",
		"A=$(x)", "A=`x`", "A=\"$(x)\"", "A=\"`x`\"", "A=${B:-1}", "A=${B", "A=${}", "A=$", "A=5$", "A=$1", "A=$?", "A=$'x'", `A=$"x"`,
		"A=~/x", "A=a:~/x", "A=*", "A={a,b}", "A=[a]", "A=a!", "A=#x", "A=<x", "A=a|b", "A =1", "1A=1", "a=1", "want_tv=x", "é=1",
		"export=1", "exportA=1 2", "HOME=/x", "PATH=/x", "XDG_STATE_HOME=/x", "LC_ALL=C", "UID=1", "RANDOM=1", "IFS=x",
		"CONF=x", "SHARE=x", "BEAM_DIR=x", "PYTHON=x", "BASH_ENV=x", "\\A=1", `A=\é`,
	} {
		if key, _, ok := plainLine(line); ok {
			t.Errorf("plainLine(%q) took it as %q", line, key)
		}
	}
}

// TestPlainLinesAsBash: whatever plainLine takes, bash reads the same from it.
func TestPlainLinesAsBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash to compare with")
	}
	sandbox(t)
	t.Setenv("B", "b  $A 'q' é")
	r := rand.New(rand.NewSource(1))
	bits := []string{"a", "1", " ", "  ", "\t", "#", "'", "'", `"`, `"`, `\`, "$B", "${B}", "$", "{", "}", "(", ")", "`", ";", "&", "|",
		"<", "*", "?", "~", "!", "=", ":", "/", ".", "-", "é", "\u00a0", "x y", "%", "+", "@", "^", "[", "]", ",", "\r", "$(", "''", `""`}
	var script strings.Builder
	var lines, want []string
	for i := 0; i < 200000 && len(lines) < 3000; i++ {
		line := []string{"", "", "export ", " \t", "export \t"}[r.Intn(5)] + "A="
		for n := r.Intn(8); n > 0; n-- {
			line += bits[r.Intn(len(bits))]
		}
		if _, _, ok := plainLine(line); !ok {
			continue
		}
		lines, want = append(lines, line), append(want, ParseSettings(line).Value("A"))
		fmt.Fprintf(&script, "%s\nprintf '%%s\\0' \"$A\"; unset A\n", line)
	}
	if len(lines) < 1000 {
		t.Fatalf("only %d lines to try", len(lines))
	}
	file := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(file, []byte(script.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bash, file).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(got) != len(want) {
		t.Fatalf("bash gave %d values for %d lines", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%q: bash has %q, Go %q", lines[i], got[i], want[i])
		}
	}
}

// TestShellNamesHasTheBashBeams: a variable the bash beam sets before it runs the config isn't
// a setting there, so a config that sets one is bash's.
func TestShellNamesHasTheBashBeams(t *testing.T) {
	b, err := os.ReadFile("../../../../.local/bin/beam")
	if err != nil {
		t.Skip("no bash beam beside core/")
	}
	before, _, found := strings.Cut(string(b), `source "$LEARNED"`)
	if !found {
		t.Fatal("the bash beam has changed: where does it run the settings?")
	}
	names := regexp.MustCompile(`(?m)(?:^|[ ;])([A-Z][A-Z0-9_]+)=`).FindAllStringSubmatch(before, -1)
	if len(names) < 10 {
		t.Fatalf("only %d variables found", len(names))
	}
	for _, n := range names {
		switch n[1] {
		case "BEAM_TV", "BEAM_SPEAKER", "BEAM_SONOS", "BEAM_LOG_DEBUG", "BEAM_VIDEO_DIRS", "BEAM_APPS", "BEAM_DEBUG", "BEAM_NO_CORE":
			continue // settings: its comments say so
		}
		if !shellNames.MatchString(n[1]) {
			t.Errorf("%s= in a config would change the bash beam's own", n[1])
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEditable(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := sandbox(t)
	mark := filepath.Join(dir, "ran")
	t.Setenv("BASH_ENV", filepath.Join(dir, "env"))
	write(t, filepath.Join(dir, "env"), "touch "+mark+"\n")
	for _, c := range []struct{ text, why string }{
		{"", ""}, {"X=$(echo a; touch " + mark + ")\nA=1\n", ""}, {"[ -f x ] && B=2\nif true; then B=1; fi\n", ""},
		{"\ufeffB=1\n", ""}, {"A=1\r\nB=2\r\n", "line 1 has a line end"}, {"B=1\n# a\u2028A=2\n", "line 2 has a line end"},
		{"if true; then\n  A=1\nelse\n  A=2\nfi\n", "line 1 is part of"}, {"B=1\nC=\"a\nA=1\n\"\n", "line 2 is part of"},
		{"B=a \\\nA=1\n", "line 1 is part of"}, {"cat <<E\nA=1\nE\n", "line 1 is part of"}, {"f() {\nA=1\n}\n", "line 1 is part of"},
		{"A=$(x)\n", "line 1 sets this"}, {"B=1\nA=1; C=2\n", "line 2 sets this"}, {"A=$B\n", ""},
	} {
		err := editable("F", c.text, "A")
		if c.why == "" && err != nil || c.why != "" && (err == nil || !strings.HasPrefix(err.Error(), "F isn't changed: "+c.why)) {
			t.Errorf("editable(%q) = %v, want %q", c.text, err, c.why)
		}
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("looking at the config ran it")
	}
	// Every write goes by it, the ones the TVs' drivers make too
	const odd = "if true; then\nBEAM_TV_a='lg 192.0.2.1'\nfi\n"
	write(t, ConfigFile(), odd)
	var unsafe Unsafe
	if err := SaveTVConf("lg", "192.0.2.2", ""); !errors.As(err, &unsafe) {
		t.Errorf("SaveTVConf: %v", err)
	}
	if b, _ := os.ReadFile(ConfigFile()); string(b) != odd {
		t.Errorf("the config is now %q", b)
	}
}

func TestUnsetLines(t *testing.T) {
	sandbox(t)
	path := ConfigFile()
	write(t, path, "# A=0\nA=1\nB=2\nexport A=3")
	if err := unsetLines(path, "A"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "# A=0\nB=2\n" {
		t.Errorf("%q", b)
	}
	write(t, path, "A=1\r\nB=2\r\n")
	if err := unsetLines(path, "A"); err == nil {
		t.Error("a file of Windows lines was changed")
	}
}
