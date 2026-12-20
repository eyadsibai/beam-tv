//go:build linux || darwin

// Package config exercises the TOML settings reader, validation, and the
// v0.11.0 explicit legacy converter. The learned file remains plain text.
package config

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const nativeTVA = "[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n"
const nativeBox = "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n"

func ran(t *testing.T, h *contract.Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path("runs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestPlain(t *testing.T) {
	h := newSameHome(t)
	h.Stub("cast", `echo "cast $*" >>'`+h.Path("runs")+`'`)
	settle(t, h, "# my TVs\n\n"+nativeBox+"[cast]\nhwenc = 'vaapi'\ndlna_port = 8799\n", nil)
	h.Beam("cast", "pause").Want(0, "", "")
	if got := ran(t, h); got != "cast pause\n" {
		t.Errorf("ran %q", got)
	}
}

// All consumers must stop before using settings when TOML is malformed.
func TestAnyOtherIsRefusedWhateverTheCommand(t *testing.T) {
	for _, c := range []struct{ name, text, diagnostic string }{
		{"duplicate key", "default = 'box'\ndefault = 'box'\n", "2: invalid TOML settings"},
		{"shell statement", nativeBox + "touch ran-it\n", "5: invalid TOML settings"},
		{"wrong type", "default = 5\n", "1: invalid or unknown TOML setting 'default'"},
		{"invalid setting", "[tv.a]\ntoken = 'private'\n", "2: invalid or unknown TOML setting 'tv.a.token'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := guardedHome(t)
			settle(t, h, c.text, nil)
			for _, args := range [][]string{{"status"}, {"tvs"}, {"vol", "5"}, {"-t", "box", "status"}, {"use", "box"},
				{"library", "list"}, {"logs", "--debug-on"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}, {"speakers", "--json"}, {"link", "none"}, {"forget", "box"}} {
				h.Beam(args...).Want(2, "", "beam: "+h.Path(configFile)+":"+c.diagnostic+"\n")
				if read(t, h, configFile) != c.text {
					t.Errorf("%v changed settings", args)
				}
			}
		})
	}
}

func refusedAt(t *testing.T, h *contract.Home, path string, line int, args ...string) {
	t.Helper()
	conf := read(t, h, configFile)
	h.Beam(args...).WantMatch(2, "", "beam: "+regexp.QuoteMeta(path)+":"+strconv.Itoa(line)+": (settings are plain |a byte order mark|invalid TOML settings)[^\n]*\n")
	if got := read(t, h, configFile); got != conf {
		t.Errorf("beam %s changed config", args)
	}
}

func TestTheLearnedFileToo(t *testing.T) {
	h := newSameHome(t)
	marker := h.Path("ran-learned")
	learned := "X=$(touch '" + marker + "'; echo tv)\n"
	settle(t, h, nativeTVA, &learned)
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

func TestACommandInItNeverRuns(t *testing.T) {
	h := guardedHome(t)
	text := nativeTVA + "TOKEN = $(echo x >>'" + h.Path("ran-it") + "'; echo secret)\necho hello\n"
	settle(t, h, text, nil)
	for _, args := range [][]string{{"use", "b"}, {"tvs"}, {"status"}} {
		refusedAt(t, h, h.Path(configFile), 4, args...)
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
	for _, c := range []struct {
		text string
		line int
	}{
		{nativeTVA + "host = $(echo 127.0.0.1)\n", 4},
		{"default = 'a'\nif true; then :; fi\n", 2},
		{"apps = [1]\n", 1},
	} {
		settle(t, h, c.text, nil)
		got := doctorSaid(t, h, "config", "TOML settings")
		if got.Status != "fail" || !strings.Contains(got.Detail, "line "+strconv.Itoa(c.line)+" of "+h.Path(configFile)) || got.Fix != "edit config.toml" || !strings.Contains(got.Detail, "TOML setting") {
			t.Errorf("doctor: %+v", got)
		}
	}
}

// The library's commands too, with its sign-in left as it was
func TestTheLibrary(t *testing.T) {
	lines := "[library.jf]\nkind = 'jellyfin'\nurl = 'http://127.0.0.1:8096'\nuser = 'u1'\nserver = 'jf-1'\n[library.px]\nkind = 'plex'\nurl = 'http://127.0.0.1:32400'\nserver = 'px-1'\n"
	for _, c := range []struct {
		before string
		line   int
	}{{"# invalid setting\nvideo_dirs = $MEDIA\n", 2}, {"if true; then MEDIA=127.0.0.1; fi\n", 1}} {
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
		name, text string
		line       int
	}{
		{"conditional", "if [ -n \"$HOME\" ]; then\n" + nativeBox, 1},
		{"command substitution", nativeBox + "[environment]\nCAST_DIR = $(echo x)\n", 6},
		{"return", nativeBox + "return 0\n", 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := guardedHome(t)
			settle(t, h, c.text, nil)
			refusedAt(t, h, h.Path(configFile), c.line, "setup")
		})
	}
}

// beam screen and the installed tv-screen compatibility link both refuse the invalid
// settings before touching the desktop.
func TestTheScreen(t *testing.T) {
	h := newSameHome(t)
	for _, tool := range []string{"hyprctl", "pactl", "sunshine", "systemctl", "systemd-run"} {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("runs")+`'; exit 1`)
	}
	settle(t, h, "default = 'desk'\n[tv.desk]\nkind = 'samsung'\nhost = '127.0.0.25'\n[screen]\nmode = $(echo 120)\n", nil)
	why := h.Path(configFile) + ":6: invalid TOML settings\n"
	for _, action := range []string{"on", "mirror", "off"} {
		h.Beam("screen", action).Want(2, "", "beam: "+why)
		h.Run("tv-screen", action).Want(2, "", "tv-screen: "+why)
	}
	if got := ran(t, h); got != "" {
		t.Errorf("ran %q", got)
	}
}

func TestTheScreenSettingsDiagnosticForTheLog(t *testing.T) {
	h := newSameHome(t)
	settle(t, h, "[screen]\nmode = $(echo fixturevalue)\n", nil)
	said := h.Path("said")
	h.With("BEAM_ERRFILE="+said).Run("tv-screen", "status").
		Want(2, "", "tv-screen: "+h.Path(configFile)+":2: invalid TOML settings\n")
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
	settle(t, h, "environment.BEAM_SONOS = 'den'\nenvironment.http_proxy = 'http://127.0.0.1:3128'\n"+
		"environment.https_proxy = 'http://127.0.0.1:3129'\nenvironment.ftp_proxy = 'http://127.0.0.1:3130'\nenvironment.all_proxy = 'socks5://127.0.0.1:1080'\n"+
		"environment.no_proxy = 'localhost,.lan'\nenvironment.HTTPS_PROXY = 'http://127.0.0.1:3131'\n[speaker.den]\nkind = 'sonos'\nhost = '127.0.0.40'\n", nil)
	h.Beam("sonos", "list_queue").Want(0, "20\n", "")
	if got := read(t, h, "seen"); got != "http://127.0.0.1:3128|http://127.0.0.1:3129|http://127.0.0.1:3130|"+
		"socks5://127.0.0.1:1080|localhost,.lan|http://127.0.0.1:3131\n" {
		t.Errorf("sonos had %q", got)
	}
}

// The explicit TV command and the old executable name refuse a nonplain config
// even when the caller supplies a TV that could otherwise be resolved.
func TestTVCommandsThroughTheCompatibilityName(t *testing.T) {
	h := newSameHome(t)
	settle(t, h, "# wrong type\ndefault = $A\n[tv.desk]\nkind = 'lg'\nhost = '127.0.0.9'\n", nil)
	said := "beam: " + h.Path(configFile) + ":2: invalid TOML settings\n"
	h.With("BEAM_TV=desk").Beam("tv", "on").Want(2, "", said)
	h.With("BEAM_TV=desk").Run("beam-core", "beam", "tv", "on").Want(2, "", said)
	h.Beam("on").Want(2, "", said)
}

// What a refusal says of the line (its value, written out) is for the terminal: the log's line
// says which line, never what's in it.
func TestARefusalsLineInTheLogHasNoValue(t *testing.T) {
	h := newSameHome(t)
	const secret = "s3cretT0ken"
	settle(t, h, "[environment]\nA = '"+secret+"'\nB = $A\n", nil)
	var log string
	for _, args := range [][]string{{"tvs"}, {"on"}, {"use", "a"}, {"library", "list"}, {"logs", "--debug-on"}, {"apps"}, {"videos"}, {"youtube", "search", "cats"}, {"cast", "pause"}, {"seek", "10"}, {"gui"}} {
		r := h.Beam(args...)
		if r.Code != 2 || !strings.Contains(r.Err, "invalid TOML settings") || strings.Contains(r.Err, secret) {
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

func TestTOMLEmptyArraysAreNotDefaults(t *testing.T) {
	h := contract.New(t)
	if err := os.MkdirAll(h.Path("Videos"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("Videos/clip.mp4", "fixture", 0o600)
	h.ConfigTOML("apps = []\nvideo_dirs = []\n")
	if got := h.Beam("apps", "--json"); got.Code != 0 || !strings.Contains(got.Out, `"apps": []`) {
		t.Errorf("empty apps: %d %q %q", got.Code, got.Out, got.Err)
	}
	if got := h.Beam("videos"); got.Code != 0 || strings.TrimSpace(got.Out) != "[]" {
		t.Errorf("empty dirs: %d %q %q", got.Code, got.Out, got.Err)
	}
	h.ConfigTOML("# defaults\n")
	if got := h.Beam("apps", "--json"); got.Code != 0 || !strings.Contains(got.Out, "Netflix") {
		t.Errorf("default apps: %d %q %q", got.Code, got.Out, got.Err)
	}
	if got := h.Beam("videos"); got.Code != 0 || !strings.Contains(got.Out, "clip.mp4") {
		t.Errorf("default dirs: %d %q %q", got.Code, got.Out, got.Err)
	}
}

func TestTOMLRejectsReservedEnvironmentKeys(t *testing.T) {
	h := contract.New(t)
	for _, key := range []string{"BEAM_TEST_NO_WOL", "BEAM_E2E_REAL", "BEAM_CONTRACT_STRICT", "BEAM_EMU_FIXTURE"} {
		h.ConfigTOML("[environment]\n" + key + " = '1'\n")
		got := h.Beam("tvs")
		if got.Code == 0 || !strings.Contains(got.Err, key) {
			t.Errorf("accepted reserved %s: %d %q", key, got.Code, got.Err)
		}
	}
}

// Invalid names reserved for device tables must not slip into environment.
func TestTOMLRejectsInvalidNamedEntries(t *testing.T) {
	h := contract.New(t)
	for _, key := range []string{"BEAM_TV_B", "BEAM_TV_", "BEAM_SPEAKER_Den", "BEAM_SONOS_Arc", "BEAM_LIBRARY_"} {
		h.ConfigTOML("[environment]\n" + key + " = '127.0.0.1'\n")
		result := h.Beam("tvs")
		if result.Code != 2 || !strings.Contains(result.Err, key) {
			t.Errorf("TOML accepted invalid named entry %s: exit %d, %q", key, result.Code, result.Err)
		}
	}
}
