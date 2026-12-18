//go:build linux || darwin

// Package config is beam's contract on the settings files (~/.config/beam/config, and the
// learned file beside the state): plain NAME=value lines, comments and blank lines, which Beam
// reads and never runs. A line that's anything else stops every command that reads them, with
// the file and the line, and how to write it plainly; nothing in the file runs.
package config

import (
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const tvs = `BEAM_TV_box="dlna 127.0.0.9"`

// newHome is a home whose config is lines, with a cast that notes it ran (ran).
func newHome(t *testing.T, lines ...string) *contract.Home {
	t.Helper()
	t.Parallel()
	h := contract.New(t)
	h.Stub("cast", `echo "cast $*" >>'`+h.Path("runs")+`'`)
	h.Config(lines...)
	return h
}

func ran(t *testing.T, h *contract.Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path("runs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// Commands of the Go beam's that read the settings: each says the same, exit 2. (The bash
// beam's own, cast say, still source them until PR B takes it away, with BEAM_NO_CORE=1 too.)
var commands = [][]string{{"status"}, {"tvs"}, {"vol", "5"}, {"-t", "box", "status"}, {"use", "box"},
	{"library", "list"}, {"logs", "--debug-on"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}}

// goOnly skips a refusal on the bash beam, which still sources the settings until PR B takes it
// away (it runs only with BEAM_NO_CORE=1 then, or without beam-core).
func goOnly(t *testing.T) {
	t.Helper()
	if !contract.InGo() {
		t.Skip("the bash beam sources the settings until PR B")
	}
}

func refused(t *testing.T, h *contract.Home, line int, why string) {
	t.Helper()
	conf := h.Path("config/beam/config")
	before, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range commands {
		h.Beam(args...).Want(2, "", "beam: "+conf+":"+strconv.Itoa(line)+": "+why+"\n")
	}
	if after, _ := os.ReadFile(conf); string(after) != string(before) { // beam use, logs --debug-on
		t.Errorf("the config is now %q", after)
	}
	if got := ran(t, h); got != "" {
		t.Errorf("ran %q", got)
	}
	if _, err := os.Stat(h.Path("ran-it")); err == nil {
		t.Error("the config ran")
	}
}

// A value with a variable: the line it means, written plainly
func TestAVariable(t *testing.T) {
	goOnly(t)
	for _, c := range []struct {
		lines []string
		line  int
		plain string
	}{
		{[]string{"BEAM_TV=box", tvs, "PORT=8799", `DLNA_PORT="$PORT"`}, 4, `DLNA_PORT=8799`},
		{[]string{"BEAM_TV=box", tvs, "TV=box", "BEAM_TV=$TV"}, 4, `BEAM_TV=box`},
		{[]string{"BEAM_TV=box", tvs, `CAST_DIR="${HOME}/films"`}, 3, `CAST_DIR=HOMEDIR/films`},
	} {
		t.Run(c.lines[len(c.lines)-1], func(t *testing.T) {
			h := newHome(t, c.lines...)
			plain := strings.ReplaceAll(c.plain, "HOMEDIR", h.Path())
			refused(t, h, c.line, "settings are plain values, which Beam doesn't run as shell: write it as "+plain)
		})
	}
}

// What only a shell could make of it: the value written out, by hand
func TestACommand(t *testing.T) {
	goOnly(t)
	for _, c := range []struct {
		lines []string
		line  int
		why   string
	}{
		{[]string{"BEAM_TV=box", tvs, `CAST_HWENC="$(touch ran-it; echo vaapi)"`}, 3,
			"settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_HWENC=value"},
		{[]string{"BEAM_TV=box", tvs, "CAST_HWENC=`touch ran-it`"}, 3,
			"settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_HWENC=value"},
		{[]string{"BEAM_TV=box", "touch ran-it", tvs}, 2,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
		{[]string{"BEAM_TV=box", tvs, "DLNA_PORT=8799 CAST_HWENC=vaapi"}, 3,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
		{[]string{"BEAM_TV=box", tvs, `[ -n "$X" ] && BEAM_TV=box`}, 3,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
	} {
		t.Run(strings.Join(c.lines, "; "), func(t *testing.T) {
			refused(t, newHome(t, c.lines...), c.line, c.why)
		})
	}
}

// Plain ones, as before: quotes of either kind, export, comments
func TestPlain(t *testing.T) {
	h := newHome(t, "# my TVs", "", "export BEAM_TV=box", `BEAM_TV_box='dlna 127.0.0.9'   # the box`,
		`CAST_HWENC="vaapi"`, "DLNA_PORT=8799")
	h.Beam("cast", "pause").Want(0, "", "")
	if got := ran(t, h); got != "cast pause\n" {
		t.Errorf("ran %q", got)
	}
}

const tvA = `BEAM_TV_a="lg 127.0.0.20"` + "\n"

// Configs that aren't plain values, and the first line that isn't one. (What the seal won't have
// in a TV's host, a $ say, is in a setting that isn't one.)
var notPlain = []struct {
	name, text string
	line       int
}{
	{"a variable", "R=den\nBEAM_VIDEO_DIRS=\"$R/x\"\nCAST_DIR=\"${R}2\"\n", 2},
	{"home", "BEAM_VIDEO_DIRS=\"$HOME\"\n", 1},
	{"escapes", "BEAM_TV_a=\"lg 127.0.0.20 x=\\\"q\\\" y=\\\\z\"\nBEAM_VIDEO_DIRS=a\\ b\\$R\n", 1},
	{"a command", "H=$(echo 127.0.0.20)\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"a command, the old way", "H=`echo 127.0.0.20`\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"more than a name", "H=films-x\nBEAM_VIDEO_DIRS=\"${H%-x}\"\nCAST_DIR=\"${N:-x}\"\n", 2},
	{"a variable set nowhere", "BEAM_VIDEO_DIRS=\"$NOWHERE\"\n", 1},
	{"a variable only beam has", "BEAM_VIDEO_DIRS=\"$CONF\"\n", 1},
	{"one set after it", "BEAM_VIDEO_DIRS=\"$R\"\nR=tv\n", 1},
	{"one of bash's own", "BEAM_VIDEO_DIRS=\"$UID\"\n", 1},
	{"an if", "if [ -n \"$HOME\" ]; then\n  H=one\nelse\n  H=two\nfi\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"a test", tvA + "[ -f /nowhere ] || H=one\n", 2},
	{"two on a line", tvA + "BEAM_TV=a H=b\n", 2},
	{"two with a semicolon", tvA + "BEAM_TV=a; H=b\n", 2},
	{"a line that goes on", "BEAM_VIDEO_DIRS=\"/a \\\n/b\"\n", 1},
	{"a quote that goes on", "BEAM_TV_a=\"lg\n127.0.0.20\"\n", 1},
	{"a quote with no end", tvA + "X=\"a\n", 2},
	{"a tilde", tvA + "BEAM_VIDEO_DIRS=~/films\n", 2},
	{"a list", tvA + "L=(a b)\n", 2},
	{"added to", tvA + "BEAM_VIDEO_DIRS+=/x\n", 2},
	{"source", tvA + ". /dev/null\n", 2},
	{"a BOM", "\ufeffBEAM_VIDEO_DIRS=/films\nBEAM_TV_b=\"lg 127.0.0.21\"\n", 1},
	{"a space that isn't one", "BEAM_TV_a=lg\u00a0127.0.0.20\n", 1},
	{"a form feed", "# one\fBEAM_TV=x\n" + tvA, 1},
	{"a shell's own variable", tvA + "kind=samsung\n", 2},
	{"a proxy as nothing reads it", tvA + "Https_Proxy=http://127.0.0.1:3128\n", 2},
}

// refusedAt is a refusal of the settings at path's line, with nothing run and nothing changed.
func refusedAt(t *testing.T, h *contract.Home, path string, line int, args ...string) {
	t.Helper()
	conf := read(t, h, configFile)
	h.Beam(args...).WantMatch(2, "", "beam: "+regexp.QuoteMeta(path)+":"+strconv.Itoa(line)+
		": (settings are plain |a byte order mark)[^\n]*\n")
	if got := read(t, h, configFile); got != conf {
		t.Errorf("beam %s changed the config to %q", args, got)
	}
}

// Any config that isn't plain values stops every command that reads it, at its first such line
func TestAnyOtherIsRefusedWhateverTheCommand(t *testing.T) {
	goOnly(t)
	for _, c := range notPlain {
		t.Run(c.name, func(t *testing.T) {
			h := newSameHome(t)
			learned := `BEAM_SPEAKER_den="heos 127.0.0.41"` + "\n"
			settle(t, h, c.text, &learned)
			for _, args := range [][]string{{"tvs"}, {"speakers", "--json"}, {"use", "a"}, {"link", "none"}, {"forget", "a"},
				{"logs", "--debug-on"}, {"status"}} {
				refusedAt(t, h, h.Path(configFile), c.line, args...)
			}
		})
	}
}

func TestTheLearnedFileToo(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	marker := h.Path("ran-learned")
	learned := "X=$(touch '" + marker + "'; echo tv)\n"
	settle(t, h, tvA, &learned)
	for _, args := range [][]string{{"tvs"}, {"use", "a"}} {
		refusedAt(t, h, h.Path(learnedFile), 1, args...)
		if got := read(t, h, learnedFile); got != learned {
			t.Errorf("beam %s changed the learned file to %q", strings.Join(args, " "), got)
		}
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Errorf("beam %s: learned substitution marker stat = %v, want not exist", strings.Join(args, " "), err)
		}
	}
}

func TestItsFirstLineThatIsnt(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	settle(t, h, tvA+"A=\"$HOME/x\"\nB=$(echo x)\n", nil)
	h.Beam("tvs").Want(2, "", "beam: "+h.Path(configFile)+":2: settings are plain values, which Beam doesn't run as shell: "+
		"write it as A="+h.Path()+"/x\n")
}

func TestACommandInItNeverRuns(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	settle(t, h, tvA+"BEAM_TV_b=\"lg 127.0.0.21\"\nTOKEN=$(echo x >>'"+h.Path("ran-it")+"'; echo secret)\necho hello\n", nil)
	for _, args := range [][]string{{"use", "b"}, {"tvs"}, {"status"}} {
		refusedAt(t, h, h.Path(configFile), 3, args...)
	}
	if _, err := os.Stat(h.Path("ran-it")); err == nil {
		t.Error("the config ran")
	}
}

// beam doctor says which line, and how to write it
func TestTheDoctorSaysWhichLine(t *testing.T) {
	h := newSameHome(t)
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		h.Stub(tool, "exit 99")
	}
	must(t, os.MkdirAll(h.Path("config/beam/keys/library"), 0o700))
	const tv = "BEAM_TV_living=\"dlna 127.0.0.9\"\n"
	for _, c := range []struct {
		text, fix string
		line      int
	}{
		{tv + "BEAM_VIDEO_DIRS=\"$HOME/a\"\nADDR=$(echo 127.0.0.9)\n", "write it as BEAM_VIDEO_DIRS=" + h.Path() + "/a", 2},
		{tv + "if true; then :; fi\n", "make it a NAME=value line, a comment or a blank line", 2},
		{"\ufeffBEAM_VIDEO_DIRS=/films\n" + tv, "a byte order mark starts the file, which makes its first line no setting: save it without one", 1},
	} {
		settle(t, h, c.text, nil)
		got := doctorSaid(t, h, "config", "plain settings")
		want := check{"config", "plain settings", "fail", "line " + strconv.Itoa(c.line) + " of " + h.Path(configFile) + " isn't a plain value", c.fix}
		if got != want {
			t.Errorf("beam doctor's plain settings: %+v, want %+v", got, want)
		}
	}
}

// The library's commands too, with its sign-in left as it was
func TestTheLibrary(t *testing.T) {
	goOnly(t)
	lines := "BEAM_LIBRARY_jf='jellyfin http://127.0.0.1:8096 user=u1 server=jf-1'\n" +
		"BEAM_LIBRARY_px='plex http://127.0.0.1:32400 server=px-1'\n"
	for _, c := range []struct {
		before string
		line   int
	}{{"MEDIA=127.0.0.1\nBEAM_VIDEO_DIRS=\"$MEDIA\"\n", 2}, {"if true; then MEDIA=127.0.0.1; fi\n", 1}} {
		t.Run(c.before, func(t *testing.T) {
			h := newSameHome(t)
			must(t, os.MkdirAll(h.Path("config/beam/keys/library"), 0o700))
			token := `{"url": "http://127.0.0.1:8096", "token": "t"}` + "\n"
			h.File("config/beam/keys/library/jf.token", token, 0o600)
			settle(t, h, c.before+lines, nil)
			for _, args := range [][]string{{"library", "list"}, {"library", "recent"}, {"library", "search", "x"},
				{"library", "remove", "jf"}} {
				refusedAt(t, h, h.Path(configFile), c.line, args...)
			}
			if got := read(t, h, "config/beam/keys/library/jf.token"); got != token {
				t.Errorf("the token is now %q", got)
			}
		})
	}
}

// beam setup stops before it asks or finds anything, and changes nothing
func TestSetup(t *testing.T) {
	for _, c := range []struct {
		name string
		text string
		line int
		why  string
	}{
		{"conditional", "if [ -n \"$HOME\" ]; then\n  BEAM_TV_box=\"dlna 127.0.0.40\"\nfi\nBEAM_TV=box\n", 1,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
		{"command substitution", "BEAM_TV=box\nBEAM_TV_box=\"dlna 127.0.0.40\"\nCAST_DIR=\"$(echo x)\"\n", 3,
			"settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_DIR=value"},
		{"return", "BEAM_TV=box\nBEAM_TV_box=\"dlna 127.0.0.40\"\nreturn 0\n", 3,
			"settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newSameHome(t)
			settle(t, h, c.text, nil)
			h.Beam("setup").Want(2, "", "beam: "+h.Path(configFile)+":"+strconv.Itoa(c.line)+": "+c.why+"\n")
			if got := read(t, h, configFile); got != c.text {
				t.Errorf("the config is now %q", got)
			}
		})
	}
}

// beam screen, and tv-screen, which the bash beam runs for it, say which line too, before
// they touch the desktop
func TestTheScreen(t *testing.T) {
	h := newSameHome(t)
	for _, tool := range []string{"hyprctl", "pactl", "sunshine", "systemctl", "systemd-run"} {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("runs")+`'; exit 1`)
	}
	h.Stub("tv-screen", `exec '`+h.Path("install/bin/beam-core")+`' tv-screen "$@"`)
	settle(t, h, "BEAM_TV=desk\nBEAM_TV_desk=\"samsung 127.0.0.25\"\nSIZE=1920x1080\nTV_SCREEN_MODE=\"${SIZE}@$(echo 120)\"\n", nil)
	why := h.Path(configFile) + ":4: settings are plain values, which Beam doesn't run as shell: " +
		"write the value out, as TV_SCREEN_MODE=value\n"
	by := "tv-screen: " // the bash beam's beam screen runs it
	if contract.InGo() {
		by = "beam: "
	}
	for _, args := range []string{"on", "mirror", "off"} {
		if !contract.InGo() && runtime.GOOS != "linux" {
			h.Beam("screen", args).Want(1, "", "beam: beam screen needs Linux (Hyprland, Sunshine and Moonlight)\n")
		} else {
			h.Beam("screen", args).Want(2, "", by+why)
		}
		h.Script("tv-screen "+args).Wait().Want(2, "", "tv-screen: "+why)
	}
	if got := ran(t, h); got != "" {
		t.Errorf("ran %q", got)
	}
}

func TestTheScreenSettingsDiagnosticForTheLog(t *testing.T) {
	h := newSameHome(t)
	settle(t, h, "MODE=fixturevalue\nTV_SCREEN_MODE=\"$MODE\"\n", nil)
	said := h.Path("said")
	h.With("BEAM_ERRFILE="+said).Script("exec '"+h.Path("install/bin/beam-core")+"' tv-screen status").Wait().
		Want(2, "", "tv-screen: "+h.Path(configFile)+":2: settings are plain values, which Beam doesn't run as shell: "+
			"write it as TV_SCREEN_MODE=fixturevalue\n")
	if got := read(t, h, "said"); got != "line 2 of the settings isn't a plain value\n" {
		t.Errorf("BEAM_ERRFILE has %q, want only the line number and problem", got)
	}
}

// The proxies, which curl and Python read in small letters (http_proxy, https_proxy, ftp_proxy,
// all_proxy, no_proxy; or in capitals), are settings too: what Beam runs has them as written.
func TestTheProxiesInSmallLetters(t *testing.T) {
	h := newSameHome(t)
	seen := h.Path("seen")
	h.Stub("sonos", `printf '%s|%s|%s|%s|%s|%s\n' "$http_proxy" "$https_proxy" "$ftp_proxy" "$all_proxy" "$no_proxy" "$HTTPS_PROXY" >'`+seen+`'; echo 20`)
	settle(t, h, sonosSettings+"http_proxy=http://127.0.0.1:3128\n"+
		"export https_proxy='http://127.0.0.1:3129'\nftp_proxy=http://127.0.0.1:3130\nall_proxy=socks5://127.0.0.1:1080\n"+
		"no_proxy=localhost,.lan\nHTTPS_PROXY=http://127.0.0.1:3131\n", nil)
	h.Beam("sonos", "list_queue").Want(0, "20\n", "")
	if got := read(t, h, "seen"); got != "http://127.0.0.1:3128|http://127.0.0.1:3129|http://127.0.0.1:3130|"+
		"socks5://127.0.0.1:1080|localhost,.lan|http://127.0.0.1:3131\n" {
		t.Errorf("sonos had %q", got)
	}
}

// beam-core tv, which the bash beam runs for a TV's command once it has read the config as
// shell (BEAM_NO_CORE=1 too), stops at settings that aren't plain values as every command does
func TestTheTVsHalf(t *testing.T) {
	h := newSameHome(t)
	settle(t, h, "A=desk\nBEAM_TV=$A\nBEAM_TV_desk='lg 127.0.0.9'\n", nil)
	said := regexp.QuoteMeta(h.Path(configFile)) + `:2: settings are plain values, which Beam doesn't run as shell: write it as BEAM_TV=desk\n`
	p := h.Script(`BEAM_TV=desk exec '` + h.Path("install/bin/beam-core") + `' tv on`)
	p.Wait().WantMatch(2, "", `beam: (?:[^\n]*/)?`+said)
	h.With("BEAM_NO_CORE=1").Beam("on").WantMatch(2, "", `(?:[^\n]*\n)*beam: (?:[^\n]*/)?`+said)
}

// What a refusal says of the line (its value, written out) is for the terminal: the log's line
// says which line, never what's in it.
func TestARefusalsLineInTheLogHasNoValue(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	const secret = "s3cretT0ken"
	settle(t, h, "BEAM_TV_a='lg 127.0.0.20'\nA="+secret+"\nB=\"$A\"\n", nil)
	var log string
	for _, args := range [][]string{{"tvs"}, {"on"}, {"use", "a"}, {"library", "list"}, {"logs", "--debug-on"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}} {
		r := h.Beam(args...)
		if r.Code != 2 || !strings.Contains(r.Err, "write it as B="+secret) {
			t.Errorf("beam %s: exit %d, %q", strings.Join(args, " "), r.Code, r.Err)
		}
		now := read(t, h, "state/beam/beam.log")
		added, ok := strings.CutPrefix(now, log)
		if !ok {
			t.Errorf("beam %s changed the previous log entries", strings.Join(args, " "))
		} else if args[0] != "logs" && !strings.Contains(added, "line 3 of the settings isn't a plain value") {
			t.Errorf("beam %s: new log entries lack the line-number diagnostic: %q", strings.Join(args, " "), added)
		}
		log = now
	}
	if strings.Contains(log, secret) {
		t.Errorf("the log is %q", log)
	}
}
