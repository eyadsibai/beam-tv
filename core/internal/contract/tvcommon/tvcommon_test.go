//go:build linux || darwin

// Package tvcommon compares the read-only settings commands with their legacy output.
package tvcommon

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// These cases parse addresses as text, including malformed addresses and ones outside
// loopback. Only the read-only settings commands run, with a scratch configuration.
type home struct {
	t               *testing.T
	config, learned string
}

var settingVars = []string{"BEAM_TV", "BEAM_SPEAKER", "BEAM_SONOS", "DLNA_PORT", "CAST_HWENC",
	"BEAM_VIDEO_DIRS", "EMPTY", "MISSING", "HOME_X", "UNSET_X"}

func newHome(t *testing.T) home {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	for _, key := range settingVars {
		t.Setenv(key, "")
	}
	return home{t, filepath.Join(root, "config/beam/config"), filepath.Join(root, "state/beam/learned")}
}

func (h home) write(settings string, learned ...string) {
	h.t.Helper()
	h.writeFile(h.config, settings)
	if len(learned) != 0 {
		h.writeFile(h.learned, learned[0])
	}
}

func (h home) writeFile(path, text string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h home) want(code int, stdout, stderr string, args ...string) {
	h.t.Helper()
	var out, errOut bytes.Buffer
	var got int
	if contract.InGo() {
		got = config.Main(args, &out, &errOut)
	} else {
		cmd := exec.Command("python3", append([]string{"-B", contract.Repo(".local/share/beam/tvcommon.py")}, args...)...)
		cmd.Dir = os.Getenv("HOME")
		cmd.Env = []string{"BEAM_NO_DISCOVERY=1", "PYTHONUTF8=1"}
		for _, name := range []string{"HOME", "PATH", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
			cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
		}
		for _, name := range settingVars {
			cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
		}
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				h.t.Fatalf("starting tvcommon: %v", err)
			}
			got = exit.ExitCode()
		}
	}
	if got != code || out.String() != stdout || errOut.String() != stderr {
		h.t.Errorf("tvcommon %q\n got %d, stdout %q, stderr %q\nwant %d, stdout %q, stderr %q",
			args, got, out.String(), errOut.String(), code, stdout, stderr)
	}
}

func (h home) ok(stdout string, args ...string) {
	h.t.Helper()
	h.want(0, stdout, "", args...)
}

func (h home) fails(code int, stderr string, args ...string) {
	h.t.Helper()
	h.want(code, "", stderr, args...)
}

func (h home) env(stdout string, args ...string) {
	h.t.Helper()
	h.ok(stdout, append([]string{"env"}, args...)...)
}

func shell(tv, kind, host, name, address, speakerKind, opts, configured string) string {
	return "BEAM_TV=" + tv + "\nBEAM_TV_KIND=" + kind + "\nBEAM_TV_HOST=" + host +
		"\nBEAM_SONOS_NAME=" + name + "\nBEAM_SONOS_HOST=" + address + "\nBEAM_SPEAKER_KIND=" + speakerKind +
		"\nBEAM_SPEAKER_OPTS=" + opts + "\nBEAM_CONFIGURED=" + configured + "\n"
}

const settingsText = `BEAM_TV=bed
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bed="androidtv 192.168.1.31"
BEAM_TV_Bad="lg 1.2.3.4"
BEAM_TV_desk="cec auto addr=5"
BEAM_TV_weird="WebOS"
BEAM_TV_kv="mac=11 dlna 10.0.0.9 =odd extra words"
BEAM_SONOS_arc=192.168.1.40
BEAM_SONOS_Kitchen=1.1.1.1
`

const learnedText = `BEAM_TV_living_room="lg 10.0.0.5 mac=00:11 sonos=old"
BEAM_TV_bed="androidtv 10.0.0.31 mac=22:33"
BEAM_TV_learned_only="samsung 10.0.0.7"
BEAM_SONOS_extra=10.0.0.50
`

const tvList = `  living_room    lg         192.168.1.20     mac=aa:bb:cc:dd:ee:ff  sonos=arc
* bed            androidtv  192.168.1.31     mac=22:33
  learned_only   samsung    10.0.0.7
  desk           cec        auto
  weird          lg
  kv             dlna       10.0.0.9         mac=11
`

const tvJSON = `[{"name": "living_room", "mac": "aa:bb:cc:dd:ee:ff", "sonos": "arc", "kind": "lg", "host": "192.168.1.20", "current": false}, {"name": "bed", "mac": "22:33", "kind": "androidtv", "host": "192.168.1.31", "current": true}, {"name": "learned_only", "kind": "samsung", "host": "10.0.0.7", "current": false}, {"name": "desk", "addr": "5", "kind": "cec", "host": "auto", "current": false}, {"name": "weird", "kind": "lg", "current": false}, {"name": "kv", "mac": "11", "": "odd", "kind": "dlna", "host": "10.0.0.9", "current": false}]
`

const usage = `  tvcommon.py env [--tv NAME] [--sonos NAME]   the chosen TV and speaker, as shell lines
  tvcommon.py tvs [--json] | speakers [--json] list them
  tvcommon.py tv-named WORD                    the TV WORD names, by name or unique prefix
  tvcommon.py add-tv NAME KIND HOST [--keep-default] | name-for KIND HOST | tv-set NAME cast ID
  tvcommon.py add-speaker NAME KIND HOST | add-sonos NAME HOST
  tvcommon.py link TV SPEAKER|none | use TV | forget TV
  tvcommon.py set KEY VALUE | unset KEY | get KEY | slug TEXT [DEFAULT] | migrate
  tvcommon.py ytsearch --stdin                 search YouTube (the search on stdin): JSON lines
`

func TestValuesAreReadAsTheShellReadsThem(t *testing.T) {
	h := newHome(t)
	t.Setenv("HOME_X", "/home/x y")
	cases := []struct {
		line, key, value string
	}{
		{"A=plain", "A", "plain"},
		{"  export   B='single quoted'  # comment", "B", "single quoted"},
		{"C=\"double $HOME_X and ${HOME_X}y and \\\"q\\\" \\\\ \\$ \\` \\x\"", "C", "double /home/x y and /home/x yy and \"q\" \\ $ ` \\x"},
		{"D=a#b", "D", "a#b"},
		{"E=a #b", "E", "a"},
		{"F=\"unterminated", "F", ""},
		{"G='unterminated", "G", ""},
		{"H=a\\ b\\", "H", "a b"},
		{"I=$HOME_X/x", "I", "/home/x y/x"},
		{"J=\"$HOME_X\"x", "J", "/home/x yx"},
		{"K=$UNSET_X:${UNSET_X}:$:$1:${A:$", "K", "::$:$1:${A:$"},
		{"L='$HOME_X'", "L", "$HOME_X"},
		{"M=", "M", ""},
		{"1N=x", "1N", ""},
		{"O =x", "O", ""},
		{" P=nbsp-indented", "P", "nbsp-indented"},
		{"exportQ=x", "exportQ", "x"},
		{"export=x", "export", "x"},
		{"# R=x", "R", ""},
		{"S=first", "S", "second"},
		{"S=second", "S", "second"},
		{"T=a\tb   c", "T", "a b c"},
		{"U=café مرحبا", "U", "café مرحبا"},
		{"V='a'\"b\"c", "V", "abc"},
		{"W=a'b c'd", "W", "ab cd"},
		{"X=\"\"", "X", ""},
		{"Y=  ", "Y", ""},
		{"Z=x;y|z", "Z", "x;y|z"},
		{"export\tZA=tabbed", "ZA", "tabbed"},
		{"ZB=\\$HOME_X", "ZB", "$HOME_X"},
		{"ZC=\"a\\nb\"", "ZC", "a\\nb"},
		{"ZD=${HOME_X}${HOME_X}", "ZD", "/home/x y/home/x y"},
		{"ZE=\"#not a comment\"", "ZE", "#not a comment"},
		{"ZF=x # y \"unterminated", "ZF", "x"},
		{"ZG=\"  spaced  \"", "ZG", "  spaced  "},
		{"zh_lower=ok", "zh_lower", "ok"},
		{"S2=keep", "S2", "keep"},
		{"S2='broken", "S2", "keep"},
		{"B1=q\u001fq", "B1", "q\u001fq"},
		{"B2=　spaced", "B2", "　spaced"},
		{"　B3=ideographic-indent", "B3", "ideographic-indent"},
		{"B4=İΣ", "B4", "İΣ"},
	}
	var text strings.Builder
	for i, c := range cases {
		text.WriteString(c.line)
		if i < 19 {
			text.WriteByte('\r')
		}
		text.WriteByte('\n')
	}
	h.write(text.String())
	for _, c := range cases {
		t.Run(c.line, func(t *testing.T) {
			t.Setenv(c.key, "")
			run := h
			run.t = t
			if c.value == "" {
				run.fails(1, "", "get", c.key)
			} else {
				run.ok(c.value+"\n", "get", c.key)
			}
		})
	}
}

func TestEveryLineBreak(t *testing.T) {
	h := newHome(t)
	h.write("A1=x\u001cA2=y\u000bA3=z\fA4=w\u001dA5=v\u001eA6=u\u0085A7=t\u2028A8=s\u2029A9=r\rA10=q\r\nA11=p\n")
	for i, want := range "xyzwvutsrqp" {
		h.ok(string(want)+"\n", "get", "A"+strconv.Itoa(i+1))
	}
}

func TestTheEnvironmentWinsAndEmptyIsUnset(t *testing.T) {
	h := newHome(t)
	h.write(`DLNA_PORT=9000
EMPTY=
`)
	h.ok("9000\n", "get", "DLNA_PORT")
	t.Setenv("DLNA_PORT", "9100")
	h.ok("9100\n", "get", "DLNA_PORT")
	t.Setenv("DLNA_PORT", "")
	h.ok("9000\n", "get", "DLNA_PORT")
	h.fails(1, "", "get", "EMPTY")
	h.fails(1, "", "get", "MISSING")
}

func TestTheExampleConfigSetsNothing(t *testing.T) {
	h := newHome(t)
	text, err := os.ReadFile(contract.Repo("examples/config"))
	if err != nil {
		t.Fatal(err)
	}
	h.write(string(text))
	h.ok("", "tvs")
	h.ok("[]\n", "tvs", "--json")
	h.env(shell("''", "''", "''", "''", "''", "''", "''", "''"))
	h.fails(1, "", "get", "BEAM_TV")
	h.fails(1, "", "get", "DLNA_PORT")
	h.fails(1, "", "get", "CAST_HWENC")
	h.fails(1, "", "get", "BEAM_VIDEO_DIRS")
}

func TestNoConfigAtAll(t *testing.T) {
	h := newHome(t)
	h.ok("[]\n", "tvs", "--json")
	h.ok("[]\n", "speakers", "--json")
}

func TestTheLearnedFileUnderTheConfigFieldByField(t *testing.T) {
	h := newHome(t)
	h.write(settingsText, learnedText)
	h.ok(tvList, "tvs")
	h.ok(tvJSON, "tvs", "--json")
	h.ok("androidtv 192.168.1.31 mac=22:33\n", "get", "BEAM_TV_bed")
	h.ok("lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc\n", "get", "BEAM_TV_living_room")
	h.ok(`  extra          sonos      10.0.0.50
  arc            sonos      192.168.1.40
`, "speakers")
	h.ok("[{\"name\": \"extra\", \"kind\": \"sonos\", \"host\": \"10.0.0.50\"}, {\"name\": \"arc\", \"kind\": \"sonos\", \"host\": \"192.168.1.40\"}]\n", "speakers", "--json")
}

func TestATVsOwnNameFieldWins(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV=foo
BEAM_TV_foo="lg 1.2.3.4 name=bar current=x"
BEAM_TV_baz="dlna 1.2.3.5"
`)
	h.ok(`* bar            lg         1.2.3.4
  baz            dlna       1.2.3.5
`, "tvs")
	h.ok("[{\"name\": \"bar\", \"current\": true, \"kind\": \"lg\", \"host\": \"1.2.3.4\"}, {\"name\": \"baz\", \"kind\": \"dlna\", \"host\": \"1.2.3.5\", \"current\": false}]\n", "tvs", "--json")
}

func TestAConfigThatIsntUTF8(t *testing.T) {
	h := newHome(t)
	h.write("# ok\nA=\xff\n")
	const message = "beam: utf-8' codec can't decode byte 0xff in position 7: invalid start byte\n"
	for _, args := range [][]string{{"tvs"}, {"tvs", "--json"}, {"speakers"}, {"get", "A"}, {"env"}} {
		h.fails(2, message, args...)
	}
}

func TestPickingATVAndASpeaker(t *testing.T) {
	h := newHome(t)
	h.write(settingsText, learnedText)
	h.env(shell("bed", "androidtv", "192.168.1.31", "''", "''", "''", "''", "1"))
	h.env(shell("living_room", "lg", "192.168.1.20", "arc", "192.168.1.40", "sonos", "''", "1"), "--tv", "living")
	h.env(shell("learned_only", "samsung", "10.0.0.7", "''", "''", "''", "''", "1"), "--tv", "samsung")
	h.env(shell("bed", "androidtv", "192.168.1.31", "arc", "192.168.1.40", "sonos", "''", "1"), "--sonos", "arc")
	h.env(shell("bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50", "sonos", "''", "1"), "--sonos", "10.0.0.50")
	h.env(shell("bed", "androidtv", "192.168.1.31", "''", "192.0.2.9", "sonos", "''", "1"), "--sonos", "192.0.2.9")
	h.env(shell("bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50", "sonos", "''", "1"), "--tv", "bed", "--sonos", "extra")
	h.env(shell("bed", "androidtv", "192.168.1.31", "''", "''", "''", "''", "1"), "--tv", "", "--sonos")
	t.Setenv("BEAM_TV", "desk")
	h.env(shell("desk", "cec", "auto", "''", "''", "''", "''", "1"))
	t.Setenv("BEAM_TV", "")
	t.Setenv("BEAM_SONOS", "arc")
	h.env(shell("bed", "androidtv", "192.168.1.31", "arc", "192.168.1.40", "sonos", "''", "1"))
}

func TestPickingErrors(t *testing.T) {
	h := newHome(t)
	h.write(settingsText, learnedText)
	h.fails(2, "beam: no TV called 'lg' (known: living_room, bed, learned_only, desk, weird, kv)\n", "env", "--tv", "lg")
	h.fails(2, "beam: no TV called 'nope' (known: living_room, bed, learned_only, desk, weird, kv)\n", "env", "--tv", "nope")
	h.fails(2, "beam: no TV called 'l' (several match: living_room, learned_only)\n", "env", "--tv", "l")
	h.fails(2, "beam: no TV called \"it's\" (known: living_room, bed, learned_only, desk, weird, kv)\n", "env", "--tv", "it's")
	h.fails(2, "beam: no speaker called 'k' (known: extra, arc)\n", "env", "--sonos", "k")
	t.Setenv("BEAM_TV", "gone")
	h.ok(strings.Replace(tvList, "* bed", "  bed", 1), "tvs")
	t.Setenv("BEAM_TV", "")
	h.write("", "")
	h.fails(2, "beam: no speaker called 'x' (known: none yet; run: beam setup)\n", "env", "--sonos", "x")
}

func TestATVNamedFirst(t *testing.T) {
	h := newHome(t)
	h.write(settingsText, learnedText)
	h.ok("bed\n", "tv-named", "bed")
	h.ok("living_room\n", "tv-named", "living")
	h.ok("living_room\n", "tv-named", "Living Room")
	h.ok("learned_only\n", "tv-named", "learned")
	h.ok("desk\n", "tv-named", "de")
	h.fails(1, "", "tv-named", "lg")
	h.fails(1, "", "tv-named", "l")
	h.fails(1, "", "tv-named", "nope")
	h.fails(1, "", "tv-named", "")
	t.Setenv("BEAM_TV", "desk")
	h.ok("bed\n", "tv-named", "bed")
	t.Setenv("BEAM_TV", "")
	h.write("", "")
	h.fails(1, "", "tv-named", "bed")
}

func TestSpeakersOfEveryKind(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_SONOS_both=10.0.0.1
BEAM_SPEAKER_den="Denon 10.0.0.2 pid=7"
BEAM_SPEAKER_amp="yamaha amp.local zone=zone2 port=8080"
BEAM_SPEAKER_bare=10.0.0.4
BEAM_SPEAKER_odd="zone=x"
BEAM_SPEAKER_cc="nest 10.0.0.6"
BEAM_SPEAKER_both="heos 10.0.0.9"
BEAM_SPEAKER_k1="heos"
BEAM_SPEAKER_Bad="heos 1.1.1.1"
BEAM_TV_tv="lg 10.0.0.20 speaker=den cast=abc"
BEAM_TV_old="lg 10.0.0.21 sonos=both speaker=amp"
`)
	h.ok("  both           heos       10.0.0.9\n"+
		"  den            heos       10.0.0.2\n"+
		"  amp            musiccast  amp.local\n"+
		"  bare           sonos      10.0.0.4\n"+
		"  odd                       \n"+
		"  cc             chromecast 10.0.0.6\n"+
		"  k1             heos       \n", "speakers")
	h.ok(`[{"name": "both", "kind": "heos", "host": "10.0.0.9"}, `+
		`{"name": "den", "pid": "7", "kind": "heos", "host": "10.0.0.2"}, `+
		`{"name": "amp", "zone": "zone2", "port": "8080", "kind": "musiccast", "host": "amp.local"}, `+
		`{"name": "bare", "kind": "sonos", "host": "10.0.0.4"}, {"name": "odd", "zone": "x", "kind": ""}, `+
		`{"name": "cc", "kind": "chromecast", "host": "10.0.0.6"}, {"name": "k1", "kind": "heos"}]`+"\n", "speakers", "--json")
	h.ok(`* tv             lg         10.0.0.20        speaker=den  cast=abc
  old            lg         10.0.0.21        sonos=both  speaker=amp
`, "tvs")
	h.env(shell("tv", "lg", "10.0.0.20", "den", "10.0.0.2", "heos", "pid=7", "1"))
	h.env(shell("old", "lg", "10.0.0.21", "amp", "amp.local", "musiccast", "'zone=zone2 port=8080'", "1"), "--tv", "old")
	h.env(shell("tv", "lg", "10.0.0.20", "both", "10.0.0.9", "heos", "''", "1"), "--sonos", "10.0.0.9")
	h.env(shell("tv", "lg", "10.0.0.20", "den", "10.0.0.2", "heos", "pid=7", "1"), "--sonos", "heos:10.0.0.2")
	h.env(shell("tv", "lg", "10.0.0.20", "''", "10.0.0.2", "musiccast", "''", "1"), "--sonos", "musiccast:10.0.0.2")
	h.env(shell("tv", "lg", "10.0.0.20", "''", "recv-1.lan", "heos", "''", "1"), "--sonos", "Marantz:recv-1.lan")
	h.env(shell("tv", "lg", "10.0.0.20", "''", "fe80::1", "musiccast", "''", "1"), "--sonos", "yamaha:fe80:0::1")
	h.env(shell("tv", "lg", "10.0.0.20", "''", "10.0.0.99", "sonos", "''", "1"), "--sonos", "10.0.0.99")
	h.env(shell("tv", "lg", "10.0.0.20", "amp", "amp.local", "musiccast", "'zone=zone2 port=8080'", "1"), "--sonos", "am")
	t.Setenv("BEAM_SPEAKER", "bare")
	t.Setenv("BEAM_SONOS", "den")
	h.env(shell("tv", "lg", "10.0.0.20", "bare", "10.0.0.4", "sonos", "''", "1"))
	t.Setenv("BEAM_SPEAKER", "")
	t.Setenv("BEAM_SONOS", "")
	h.env(shell("tv", "lg", "10.0.0.20", "''", "010.0.0.1", "sonos", "''", "1"), "--sonos", "sonos:010.0.0.1")
	h.fails(2, "beam: not a host name or IP address: 'a..b\n", "env", "--sonos", "heos:a..b")
	h.fails(2, "beam: not a host name or IP address: '-x\n", "env", "--sonos", "heos:-x")
	h.fails(2, "beam: no speaker called 'foo:10.0.0.1' (known: both, den, amp, bare, odd, cc, k1)\n", "env", "--sonos", "foo:10.0.0.1")
}

func TestASpeakerLinkInTheConfigReplacesTheLearnedOne(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_a="lg 1.1.1.1 speaker=den"
BEAM_TV_b="lg 1.1.1.2 mac=m"
BEAM_TV_c="lg 1.1.1.3 sonos="
`, `BEAM_TV_a="lg 9.9.9.1 sonos=old mac=x"
BEAM_TV_b="lg 9.9.9.2 sonos=old speaker=s"
BEAM_TV_c="lg 9.9.9.3 speaker=s"
`)
	h.ok("lg 1.1.1.1 mac=x speaker=den\n", "get", "BEAM_TV_a")
	h.ok("lg 1.1.1.2 sonos=old speaker=s mac=m\n", "get", "BEAM_TV_b")
	h.ok("lg 1.1.1.3 speaker=s\n", "get", "BEAM_TV_c")
}

func TestQuotingInEnv(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_q="lg it's"
BEAM_TV_u="lg café:1"
BEAM_TV_s="lg a@b%c+d:f,g.h/i-j_k"
`)
	h.env(shell("q", "lg", "'it'\"'\"'s'", "''", "''", "''", "''", "1"))
	h.env(shell("u", "lg", "'café:1'", "''", "''", "''", "''", "1"), "--tv", "u")
	h.env(shell("s", "lg", "a@b%c+d:f,g.h/i-j_k", "''", "''", "''", "''", "1"), "--tv", "s")
}

func TestJSONEscapesLikePython(t *testing.T) {
	h := newHome(t)
	h.write("BEAM_TV_u=\"lg hé📺 mac=\\\"x\\\\y\\\"\tsonos=\u0001\"\n")
	h.ok("[{\"name\": \"u\", \"mac\": \"\\\"x\\\\y\\\"\", \"sonos\": \"\\u0001\", \"kind\": \"lg\", \"host\": \"h\\u00e9\\ud83d\\udcfa\", \"current\": true}]\n", "tvs", "--json")
}

func TestUsage(t *testing.T) {
	h := newHome(t)
	h.fails(2, usage, "tvs", "x")
	h.fails(2, usage, "bogus")
	h.fails(2, usage)
	h.fails(2, usage, "get")
	h.fails(2, usage, "slug", "a", "b", "c")
}
