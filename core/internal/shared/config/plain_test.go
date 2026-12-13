package config

import (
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

// TestSource: which files Go reads, by the variables in them, and what it puts in the environment.
func TestSource(t *testing.T) {
	sandbox(t)
	t.Setenv("XDG_DATA_HOME", "") // back as it was afterwards
	t.Setenv("ELSEWHERE", "x")    // in the environment, but not one of those a config may go by here
	t.Setenv("R", "")
	t.Setenv("BEAM_TV_a", "")
	for _, c := range []struct {
		learned, conf string
		plain         bool
		tv            string
	}{
		{"", "R=den\nBEAM_TV_a=\"lg $R  x\"\n", true, "lg den  x"},
		{"R=den\n", "BEAM_TV_a=lg-$R\n", true, "lg-den"},
		{"R=$(x)\n", "BEAM_TV_a=lg\n", false, ""},
		{"", "BEAM_TV_a=$HOME\n", true, os.Getenv("HOME")},
		{"", "BEAM_TV_a=$ELSEWHERE\n", false, ""},
		{"", "BEAM_TV_a=$XDG_DATA_HOME\n", false, ""},      // isn't set
		{"", "BEAM_TV_a=lg\n", true, ""},                   // with no $ there's no need
		{"", "R=den\nBEAM_TV_a=lg-$R\nR=kit\n", false, ""}, // den to bash
		{"", "R=den\nR=kit\nBEAM_TV_a=lg-$R\n", true, "lg-kit"},
		{"R=den\nBEAM_TV_a=lg-$R\n", "R=kit\n", false, ""},
		{"R=den\n", "R=\"$R x\"\nBEAM_TV_a=$R\n", false, ""},
	} {
		os.Unsetenv("XDG_DATA_HOME")
		os.Setenv("BEAM_TV_a", "")
		write(t, LearnedFile(), c.learned)
		write(t, ConfigFile(), c.conf)
		plain, err := Source()
		if err != nil || plain != c.plain || os.Getenv("BEAM_TV_a") != c.tv {
			t.Errorf("%q, %q: %v %v, BEAM_TV_a=%q", c.learned, c.conf, plain, err, os.Getenv("BEAM_TV_a"))
		}
	}
}
