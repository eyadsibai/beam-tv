package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// sandbox gives the test a scratch home, and none of the user's TV settings, so nothing
// here can read the real config or reach a real TV.
func sandbox(t *testing.T, config string) string {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"XDG_DATA_HOME": filepath.Join(home, "share"), "XDG_CACHE_HOME": filepath.Join(home, "cache"),
		"BEAM_TV": "", "LGTV_HOST": "", "SAMSUNGTV_HOST": "", "ANDROIDTV_HOST": "", "CAST_HOST": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "", "BEAM_NO_CORE": "",
		"BEAM_SCRIPT": "", "BEAM_CORE_DECLINED": "", "BEAM_NO_DISCOVERY": "1"} {
		t.Setenv(k, v)
	}
	dir := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(filepath.Join(dir, "scenes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// handedOver stubs the handover to the bash beam and returns what it was given.
func handedOver(t *testing.T) *[][]string {
	t.Helper()
	var got [][]string
	old := handOver
	handOver = func(script string, argv, env []string) error {
		got = append(got, append([]string{script}, argv...), env)
		return os.ErrProcessDone
	}
	t.Cleanup(func() { handOver = old })
	return &got
}

func TestOptions(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_TV", "env")
	t.Setenv("BEAM_SONOS", "son")
	for _, c := range []struct {
		args        []string
		rest        []string
		tv, speaker string
		ok          bool
	}{
		{[]string{"vol"}, []string{"vol"}, "env", "son", true},
		{[]string{"-t", "a", "--tv", "b", "vol", "-t", "x"}, []string{"vol", "-t", "x"}, "b", "son", true},
		{[]string{"--tv=c", "-s", "d", "mute"}, []string{"mute"}, "c", "d", true},
		{[]string{"--speaker=e", "--sonos", "f"}, []string{}, "env", "f", true},
		{[]string{"--sonos=g", "on"}, []string{"on"}, "env", "g", true},
		{[]string{"-t"}, nil, "env", "son", false},
		{[]string{"on", "-s"}, []string{"on", "-s"}, "env", "son", true},
	} {
		b := &beam{}
		rest, ok := b.options(c.args)
		if ok != c.ok || ok && !slices.Equal(rest, c.rest) || ok && (b.wantTV != c.tv || b.wantSp != c.speaker) {
			t.Errorf("options(%q) = %q %v, tv %q speaker %q", c.args, rest, ok, b.wantTV, b.wantSp)
		}
	}
	t.Setenv("BEAM_SONOS", "")
	t.Setenv("BEAM_SPEAKER", "spk")
	if b := (&beam{}); func() bool { b.options(nil); return b.wantSp != "spk" }() {
		t.Error("BEAM_SPEAKER isn't read")
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		words []string
		op    op
		rest  []string
	}{
		{nil, opNone, nil},
		{[]string{"status"}, opStatus, []string{}},
		{[]string{"status", "--json"}, opStatusJSON, []string{"--json"}},
		{[]string{"on"}, opOn, []string{}},
		{[]string{"tv", "on"}, opOn, []string{}},
		{[]string{"off"}, opOff, []string{}},
		{[]string{"tv", "off"}, opOff, []string{}},
		{[]string{"off", "--in", "45m"}, opNone, nil},
		{[]string{"tv", "off", "--in=1h"}, opNone, nil},
		{[]string{"off", "--cancel"}, opNone, nil},
		{[]string{"vol", "up"}, opVol, []string{"up"}},
		{[]string{"volume"}, opVol, []string{}},
		{[]string{"mute"}, opMute, []string{}},
		{[]string{"unmute"}, opUnmute, []string{}},
		{[]string{"pipe"}, opPipe, []string{}},
		{[]string{"remote"}, opRemote, []string{}},
		{[]string{"tv", "pipe"}, opPipe, []string{}}, // the bar's: the TV's own, whatever speaker is linked
		{[]string{"tv", "remote"}, opRemote, []string{}},
		{[]string{"tv"}, opTVHelp, nil},
		{[]string{"tv", "--help"}, opTVHelp, nil},
		{[]string{"tv", "vol"}, opVol, []string{}},
		{[]string{"tv", "volume", "5"}, opVol, []string{"5"}},
		{[]string{"tv", "status"}, opTVStatus, []string{}},
		{[]string{"tv", "status", "--json"}, opTVStatus, []string{"--json"}},
		{[]string{"tv", "screen", "off"}, opTVScreen, []string{"off"}},
		{[]string{"tv", "host"}, opTVHost, []string{}},
		{[]string{"tv", "foreground"}, opTVForeground, []string{}},
		{[]string{"tv", "apps", "--json"}, opTVApps, []string{"--json"}},
		{[]string{"tv", "hdmi", "2"}, opInput, []string{"2"}},
		{[]string{"tv", "cast", "x.mp4"}, opTVCast, []string{"x.mp4"}},
		{[]string{"tv", "frob"}, opTVUnknown, []string{"frob"}},
		{[]string{"app"}, opApp, []string{}},
		{[]string{"app", "netflix", "--params", "{}"}, opApp, []string{"netflix", "--params", "{}"}},
		{[]string{"close", "--home", "plex"}, opClose, []string{"--home", "plex"}},
		{[]string{"input", "2"}, opInput, []string{"2"}},
		{[]string{"key", "up", "down"}, opKey, []string{"up", "down"}},
		{[]string{"notify", "hi"}, opNotify, []string{"hi"}},
		{[]string{"tv", "app", "netflix"}, opApp, []string{"netflix"}},
		{[]string{"tv", "input"}, opInput, []string{}},
		{[]string{"apps"}, opNone, nil}, // the favourites (tvapps.py), not the TV's list
		{[]string{"apps", "--json"}, opNone, nil},
		{[]string{"apps", "--refresh"}, opNone, nil},
		{[]string{"apps", "--all"}, opAppsAll, []string{"--all"}},
		{[]string{"apps", "--json", "--all"}, opAppsAll, []string{"--json", "--all"}},
		{[]string{"apps", "--all", "--refresh"}, opNone, nil}, // the bash beam says it's wrong
		{[]string{"cast", "x"}, opNone, nil},
		{[]string{"open", "https://example.com"}, opOpen, []string{"https://example.com"}},
		{[]string{"type", "--enter", "hi"}, opType, []string{"--enter", "hi"}},
		{[]string{"gridtype", "--replace", "dune"}, opGridType, []string{"--replace", "dune"}},
		{[]string{"shot", "-"}, opShot, []string{"-"}},
		{[]string{"peek", "2"}, opPeek, []string{"2"}},
		{[]string{"play"}, opMedia, []string{"play"}},
		{[]string{"ff", "x"}, opMedia, []string{"ff", "x"}},
		{[]string{"rew"}, opMedia, []string{"rew"}},
		{[]string{"pair"}, opPair, []string{}},
		{[]string{"devmode", "renew", "--quiet"}, opDevmode, []string{"renew", "--quiet"}},
		{[]string{"tv", "play"}, opMedia, []string{"play"}},
		{[]string{"tv", "shot"}, opShot, []string{}},
		{[]string{"tv", "devmode"}, opTVDevmode, []string{}},
		{[]string{"youtube", "x"}, opYoutube, []string{"x"}},
		{[]string{"youtube", "--stdin"}, opYoutube, []string{"--stdin"}},
		{[]string{"youtube", "search", "--on-tv", "rain"}, opYoutubeSearch, []string{"--on-tv", "rain"}},
		{[]string{"youtube", "search"}, opYoutubeSearch, []string{}},
		{[]string{"tv", "youtube", "x"}, opYoutube, []string{"x"}},
		{[]string{"tv", "yt", "x"}, opYoutube, []string{"x"}},
		{[]string{"tv", "ytsearch", "x"}, opTVYtsearch, []string{"x"}},
		{[]string{"ytsearch", "x"}, opNone, nil},
		{[]string{"next"}, opNone, nil},
		{[]string{"sonos"}, opSonos, []string{}},
		{[]string{"sonos", "mute", "on"}, opSonos, []string{"mute", "on"}},
		{[]string{"tv", "sonos"}, opTVUnknown, []string{"sonos"}},
	} {
		o, rest := parse(c.words)
		if tvForm(c.words) && !tvOnOff(c.words) { // an LG TV's beam tv <command>: lgtv's
			if o != opNone {
				t.Errorf("parse(%q) = %v, want none: the TV's tool's", c.words, o)
			}
			o, rest = parseTool("lg", c.words[1:])
		}
		if o != c.op || o != opNone && !slices.Equal(rest, c.rest) {
			t.Errorf("parse(%q) = %v %q, want %v %q", c.words, o, rest, c.op, c.rest)
		}
	}
}

func TestVolumeLevel(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "7": 7, "007": 7, "100": 100, "150": 100, "99999999999999999999": 100,
		"٣": 3, "١٢": 12} {
		if got, ok := volumeLevel(in); !ok || got != want {
			t.Errorf("volumeLevel(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "-5", "1.5", "loud", "+", " 5"} {
		if _, ok := volumeLevel(in); ok {
			t.Errorf("volumeLevel(%q) is a level", in)
		}
	}
}

// The commands the bash beam has are the words that never name a TV, here and there.
func TestBashCommandsAreTheBashBeams(t *testing.T) {
	src, err := os.ReadFile("../../../.local/bin/beam")
	if err != nil {
		t.Skip("the bash beam isn't here:", err)
	}
	m := regexp.MustCompile(`(?m)^is_command\(\) \{\n  \[\[ \$1 == @\(([^)]*)\) \]\]`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no is_command in the bash beam")
	}
	theirs := strings.Split(string(m[1]), "|")
	ours := slices.Clone(bashCommands)
	sort.Strings(theirs)
	sort.Strings(ours)
	if !slices.Equal(theirs, ours) {
		t.Errorf("bash beam's commands %q, the Go beam's %q", theirs, ours)
	}
	// and every command main() has is one of them
	body := src[bytes.Index(src, []byte("\nmain() {")):]
	for _, l := range regexp.MustCompile(`(?m)^    ([a-z|-]+)\)`).FindAllSubmatch(body, -1) {
		for _, w := range strings.Split(string(l[1]), "|") {
			if !isBashCommand(w) {
				t.Errorf("beam's main has %q, which isn't in bashCommands", w)
			}
		}
	}
}

func TestDeclinedHandsTheRunBack(t *testing.T) {
	home := sandbox(t, "BEAM_TV_box=\"dlna 127.0.0.9\"\nBEAM_TV_living=\"lg 127.0.0.8\"\n"+
		"BEAM_TV_den=\"lg 127.0.0.7 speaker=bar\"\nBEAM_SPEAKER_bar=\"heos 127.0.0.6\"\n"+
		"BEAM_TV_sam=\"samsung 127.0.0.5\"\n")
	// a scene from before youtube was a command: beam youtube alone still runs it, in bash
	if err := os.WriteFile(filepath.Join(home, "config", "beam", "scenes", "youtube"), []byte("vol 20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		env  map[string]string
	}{
		{[]string{"apps"}, nil},
		{[]string{"-t", "box", "vol"}, nil},
		{[]string{"box", "vol", "3"}, nil},
		{[]string{"vol"}, map[string]string{"BEAM_TV": "box"}},
		{[]string{"off", "--in", "5m"}, nil},
		{[]string{"-t"}, nil},
		{[]string{"-t", "kitchen", "vol"}, nil}, // the bash beam says there's no such TV
		{[]string{"vol"}, map[string]string{"BEAM_NO_CORE": "1"}},
		{[]string{"nope", "vol"}, nil},
		{[]string{"box", "pipe"}, nil}, // another kind of TV
		{[]string{"remote"}, map[string]string{"BEAM_TV": "box"}},
		{[]string{"tv", "pipe"}, map[string]string{"BEAM_TV": "box"}},
		{[]string{"box", "app", "netflix"}, nil}, // another kind of TV
		{[]string{"-t", "box", "input"}, nil},
		{[]string{"key", "up"}, map[string]string{"BEAM_TV": "box"}},
		{[]string{"tv", "notify", "x"}, nil},
		{[]string{"box", "apps", "--all"}, nil},
		{[]string{"apps", "--json"}, nil},
		{[]string{"box", "open", "https://example.com"}, nil}, // another kind of TV
		{[]string{"-t", "box", "type", "hi"}, nil},
		{[]string{"shot"}, map[string]string{"BEAM_TV": "box"}},
		{[]string{"box", "play"}, nil},
		{[]string{"box", "pair"}, nil},
		{[]string{"box", "devmode", "renew"}, nil},
		{[]string{"tv", "play"}, nil},
		{[]string{"box", "youtube", "x"}, nil}, // another kind of TV
		{[]string{"box", "youtube", "search", "--on-tv", "x"}, nil},
		{[]string{"-t", "box", "youtube", "search", "x"}, nil},
		{[]string{"youtube"}, map[string]string{"BEAM_TV": "living"}}, // the scene called youtube
		{[]string{"tv", "youtube", "x"}, nil},
		{[]string{"-t", "living"}, nil}, // options alone: no command words at all
		{[]string{"--tv=living", "-s", "den"}, nil},
		// what only the bash beam does for a Samsung TV
		{[]string{"-t", "sam", "tv", "find"}, nil},
		{[]string{"sam", "devmode"}, nil},
		{[]string{"-t", "sam", "youtube", "search", "--on-tv", "x"}, nil},
	} {
		got := handedOver(t)
		for k, v := range c.env {
			t.Setenv(k, v)
		}
		var stderr bytes.Buffer
		b := &beam{argv: c.args, env: []string{"A=1", "BEAM_SCRIPT=x", "BEAM_CORE_DECLINED=old", "BEAM_LOG_START=1"},
			script: script, stdout: &bytes.Buffer{}, stderr: &stderr, start: time.UnixMicro(1765400000123456)}
		if code := b.run(context.Background(), c.args); code != 127 || len(*got) != 2 {
			t.Errorf("%q: exit %d, handed over %q", c.args, code, *got)
			continue
		}
		if argv := (*got)[0]; !slices.Equal(argv, append([]string{script}, c.args...)) {
			t.Errorf("%q: handed over %q", c.args, argv)
		}
		// BEAM_LOG_START: when the run began, for the bash beam's log line
		if env := (*got)[1]; !slices.Equal(env, []string{"A=1", "BEAM_CORE_DECLINED=1", "BEAM_LOG_START=1765400000123456"}) {
			t.Errorf("%q: environment %q", c.args, env)
		}
		for k := range c.env {
			t.Setenv(k, "")
		}
	}
}

// beam tv <command> goes by the TV's kind: for a kind in toolKinds, its tool's command, run
// as that tool ran it (parseTool: lgtv's for LG, samsungtv's for Samsung and cectv's for
// HDMI-CEC, with any speaker linked); for the others, its tool's still, in bash. beam tv on and off are beam's own, for every kind.
func TestTVCommandRouting(t *testing.T) {
	sandbox(t, "BEAM_TV=living\nBEAM_TV_living=\"lg 127.0.0.8\"\n"+
		"BEAM_TV_den=\"lg 127.0.0.7 speaker=bar\"\nBEAM_SPEAKER_bar=\"heos 127.0.0.6\"\n"+
		"BEAM_TV_box=\"cec\"\nBEAM_TV_hall=\"cec speaker=bar\"\nBEAM_TV_sam=\"samsung 127.0.0.5\"\n"+
		"BEAM_TV_kit=\"chromecast 127.0.0.4\"\nBEAM_TV_nook=\"nest 127.0.0.3 speaker=bar\"\n"+
		"BEAM_TV_sal=\"samsung 127.0.0.2 speaker=bar\"\n")
	t.Setenv("PATH", t.TempDir()) // no cec-client: a command Go takes fails in Go, at once
	script := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args   []string
		inBash bool
		cec    bool // an HDMI-CEC TV (in Go everywhere: off Linux it says it needs Linux)
	}{
		// LG: lgtv's commands, in Go, with a speaker linked too (the TV's own volume)
		{[]string{"tv", "--help"}, false, false},
		{[]string{"-t", "living", "tv", "host"}, false, false},
		{[]string{"-t", "living", "tv", "frob"}, false, false},
		{[]string{"-t", "den", "tv", "--help"}, false, false},
		{[]string{"-t", "den", "tv", "vol", "7"}, false, false},
		{[]string{"den", "tv", "mute"}, false, false},
		{[]string{"-t", "den", "vol", "7"}, false, false}, // beam vol: the speaker's
		{[]string{"-t", "den", "status"}, false, false},   // with the speaker's line
		{[]string{"-t", "den", "status", "--json"}, false, false},
		{[]string{"-t", "den", "pipe"}, false, false},
		{[]string{"tv"}, false, false}, // lgtv's help (opTVHelp)
		{[]string{"-t", "den", "tv"}, false, false},
		{[]string{"tv", "off", "--in", "5"}, true, false}, // the sleep timer: bash's
		{[]string{"-t", "den", "tv", "off", "--in", "5"}, true, false},
		// HDMI-CEC: cectv's commands, in Go
		{[]string{"-t", "box", "tv", "status"}, false, true},
		{[]string{"-t", "box", "tv", "hdmi", "2"}, false, true},
		{[]string{"-t", "box", "tv", "next"}, false, true},
		{[]string{"-t", "box", "tv", "vol", "7"}, false, true},
		{[]string{"box", "tv", "key", "UP"}, false, true},
		{[]string{"-t", "box", "tv", "pair"}, false, true}, // cectv's refusals by name, said in Go
		{[]string{"-t", "box", "tv", "apps"}, false, true},
		{[]string{"-t", "box", "pair"}, false, true},
		{[]string{"-t", "box", "shot"}, false, true},
		{[]string{"-t", "box", "tv", "host"}, false, true},
		{[]string{"-t", "box", "tv", "find"}, false, true},
		{[]string{"-t", "box", "tv", "--help"}, false, true},
		{[]string{"-t", "box", "tv"}, false, true}, // its help
		{[]string{"-t", "box", "tv", "on"}, false, true},
		// HDMI-CEC with a speaker: the TV's own volume, in Go
		{[]string{"-t", "hall", "tv", "vol", "7"}, false, true},
		{[]string{"-t", "hall", "tv", "mute"}, false, true},
		{[]string{"-t", "hall", "tv", "status"}, false, true},
		{[]string{"-t", "hall", "tv", "pipe"}, false, true},
		{[]string{"-t", "hall", "pipe"}, false, true},
		{[]string{"-t", "hall", "status"}, false, true},
		{[]string{"-t", "hall", "tv", "hdmi", "2"}, false, true},
		// Samsung: samsungtv's, in Go, with a speaker linked too (the TV's own volume)
		{[]string{"-t", "sam", "tv", "vol", "7"}, false, false},
		{[]string{"sam", "tv", "key", "UP"}, false, false},
		{[]string{"-t", "sam", "tv", "--help"}, false, false},
		{[]string{"-t", "sam", "tv"}, false, false},
		{[]string{"-t", "sam", "tv", "frob"}, false, false},
		{[]string{"-t", "sam", "tv", "find"}, true, false}, // beam discover, in bash
		{[]string{"-t", "sam", "tv", "off", "--in", "5"}, true, false},
		{[]string{"-t", "sal", "tv", "vol", "7"}, false, false},
		{[]string{"-t", "sal", "tv", "mute"}, false, false},
		{[]string{"-t", "sal", "tv", "unmute"}, false, false},
		{[]string{"sal", "tv", "status"}, false, false},
		{[]string{"-t", "sal", "tv", "remote"}, false, false},
		{[]string{"-t", "sal", "tv", "pipe"}, false, false},
		{[]string{"-t", "sal", "pipe"}, false, false}, // Samsung hasn't one: said in Go, speaker or not
		{[]string{"-t", "sal", "vol"}, false, false},  // the speaker's
		{[]string{"-t", "sal", "status"}, false, false},
		// Google Cast: in Go, with a speaker linked too (the device's own volume), but casting
		{[]string{"-t", "kit", "tv", "vol", "7"}, false, false},
		{[]string{"-t", "nook", "tv", "vol", "7"}, false, false},
		{[]string{"-t", "nook", "tv", "mute"}, false, false},
		{[]string{"-t", "nook", "vol", "7"}, false, false}, // the speaker's
		{[]string{"-t", "kit", "tv", "status"}, false, false},
		{[]string{"-t", "nook", "tv", "status"}, false, false},
		{[]string{"-t", "kit", "tv", "host"}, false, false},
		{[]string{"-t", "kit", "tv", "frob"}, false, false},
		{[]string{"-t", "kit", "tv", "cast", "x.mp4"}, true, false}, // beam cast, in bash
		{[]string{"-t", "kit", "tv", "off", "--in", "5"}, true, false},
		{[]string{"-t", "nook", "status"}, false, false}, // with the speaker's line
	} {
		got := handedOver(t)
		var stdout, stderr bytes.Buffer
		b := &beam{argv: c.args, script: script, stdout: &stdout, stderr: &stderr}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		code := b.run(ctx, c.args)
		cancel()
		if handed := len(*got) != 0; handed != c.inBash {
			t.Errorf("%q: exit %d, handed over %q, %q", c.args, code, *got, stderr.String())
		}
		// beam tv alone: the kind's help, exit 0
		help := "beam tv"
		if c.cec {
			help = "over HDMI-CEC"
		}
		if !c.inBash && c.args[len(c.args)-1] == "tv" && (code != 0 || !strings.Contains(stdout.String(), help)) {
			t.Errorf("%q: exit %d, %q: not the help", c.args, code, stdout.String())
		}
	}
}

// With no TV set up, beam tv <command> is an LG TV's (found by LGTV_HOST or mDNS), in Go.
func TestTVCommandWithNoTVSetUp(t *testing.T) {
	sandbox(t, "")
	got := handedOver(t)
	var stdout, stderr bytes.Buffer
	args := []string{"tv", "--help"}
	b := &beam{argv: args, script: filepath.Join(t.TempDir(), "beam"), stdout: &stdout, stderr: &stderr}
	if code := b.run(context.Background(), args); code != 0 || len(*got) != 0 || stdout.Len() == 0 {
		t.Errorf("exit %d, handed over %q, %q %q", code, *got, stdout.String(), stderr.String())
	}
}

// beam-core tv <command>: on and off are beam's own, the rest the tool's (lgtv's, samsungtv's,
// androidtv's, cectv's), and help with none.
func TestHalfOp(t *testing.T) {
	for _, c := range []struct {
		kind string
		args []string
		want op
	}{
		{"samsung", []string{"on"}, opOn},
		{"samsung", []string{"off"}, opOff},
		{"samsung", []string{"--help"}, opTVHelp},
		{"samsung", nil, opTVHelp},
		{"samsung", []string{"vol", "5"}, opVol},
		{"samsung", []string{"status"}, opTVStatus},
		{"samsung", []string{"off", "--in", "5"}, opTVUnknown},
		{"samsung", []string{"frob"}, opTVUnknown},
		{"lg", []string{"on"}, opOn},
		{"lg", []string{"off"}, opOff},
		{"lg", []string{"--help"}, opTVHelp},
		{"lg", nil, opTVHelp},
		{"lg", []string{"vol", "5"}, opVol},
		{"lg", []string{"status"}, opTVStatus},
		{"lg", []string{"off", "--in", "5"}, opTVUnknown},
		{"lg", []string{"frob"}, opTVUnknown},
		{"androidtv", []string{"on"}, opOn},
		{"androidtv", []string{"off"}, opOff},
		{"androidtv", []string{"--help"}, opToolHelp},
		{"androidtv", nil, opToolHelp},
		{"androidtv", []string{"vol", "5"}, opVol},
		{"androidtv", []string{"status"}, opToolStatus},
		{"androidtv", []string{"adb", "setup"}, opToolCommand},
		{"androidtv", []string{"moonlight"}, opToolCommand},
		{"androidtv", []string{"pipe"}, opPipe},
		{"androidtv", []string{"off", "--in", "5"}, opTVUnknown},
		{"androidtv", []string{"devmode"}, opTVUnknown},
		{"androidtv", []string{"frob"}, opTVUnknown},
	} {
		if got, _ := halfOp(c.kind, c.args); got != c.want {
			t.Errorf("halfOp(%q, %q) = %v, want %v", c.kind, c.args, got, c.want)
		}
	}
	// find is the bash beam's on a Samsung TV (it runs beam discover), so never sent here
	if got, _ := halfOp("samsung", []string{"find"}); got != opTVUnknown {
		t.Errorf("samsung's find: %v", got)
	}
}

// beam-core tv goes by the kind of the TV the bash beam names in BEAM_TV: in its kind's
// voice for an LG, Samsung, Android, Google Cast or HDMI-CEC TV, and refused for the rest.
func TestHalfByKind(t *testing.T) {
	sandbox(t, "BEAM_TV=sam\nBEAM_TV_sam=\"samsung 127.0.0.5\"\nBEAM_TV_living=\"lg 127.0.0.8\"\n"+
		"BEAM_TV_box=\"dlna 127.0.0.4\"\nBEAM_TV_lounge=\"androidtv 127.0.0.9\"\nBEAM_TV_kit=\"chromecast 127.0.0.3\"\n"+
		"BEAM_TV_nowhere=\"chromecast\"\n")
	t.Setenv("CAST_HOST", "")
	cant := func(verb string) string {
		return "beam: kit is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, " +
			"stop, youtube work; '" + verb + "' doesn't\n"
	}
	for _, c := range []struct {
		tv   string
		args []string
		code int
		out  string
		err  string
	}{
		{"sam", []string{"host"}, 0, "127.0.0.5\n", ""},
		{"", []string{"host"}, 0, "127.0.0.5\n", ""},
		{"sam", []string{"foreground"}, 1, "", "samsungtv: unknown command 'foreground'; see: beam tv --help\n"},
		{"sam", []string{"find"}, 1, "", "samsungtv: unknown command 'find'; see: beam tv --help\n"},
		{"sam", []string{"cast"}, 1, "", "samsungtv: usage: beam tv cast <file|dir|url>...   (see: cast --help)\n"},
		{"sam", nil, 0, samsungHelp, ""},
		{"living", []string{"host"}, 0, "127.0.0.8\n", ""},
		{"living", nil, 0, tvHelpText, ""},
		{"living", []string{"frob"}, 1, "", "lgtv: unknown command 'frob'; see: beam tv --help\n"},
		{"box", []string{"status"}, 2, "", "beam: box is a dlna TV; beam-core tv has LG, Samsung, Android, Google Cast and HDMI-CEC TVs only\n"},
		{"lounge", []string{"host"}, 0, "127.0.0.9\n", ""},
		{"lounge", nil, 0, androidtvHelp + "\n", ""},
		{"lounge", []string{"notify", "hi"}, 2, "", "beam: the lounge (androidtv) can't show a message\n"},
		{"lounge", []string{"frob"}, 1, "", "androidtv: unknown command 'frob'; see: beam tv --help\n"},
		{"kit", []string{"host"}, 0, "127.0.0.3\n", ""},
		{"kit", nil, 1, "", cant("")},
		{"kit", []string{"--help"}, 1, "", cant("--help")},
		{"kit", []string{"off"}, 1, "", cant("off")},
		{"kit", []string{"apps", "--json"}, 1, "", cant("apps")},
		{"kit", []string{"devmode"}, 1, "", cant("devmode")},
		{"kit", []string{"frob"}, 1, "", cant("frob")},
		{"kit", []string{"youtube"}, 1, "", "beam: usage: beam tv youtube <url|id>\n"},
		{"nowhere", []string{"host"}, 1, "", "beam: set BEAM_TV_HOST=<ip> in " + config.ConfigFile() + " (or run: beam setup)\n"},
	} {
		t.Setenv("BEAM_TV", c.tv)
		var stdout, stderr bytes.Buffer
		b := &beam{argv: c.args, stdout: &stdout, stderr: &stderr, half: true}
		if code := b.tvHalf(context.Background(), c.args); code != c.code || stdout.String() != c.out || stderr.String() != c.err {
			t.Errorf("%s %q: exit %d, %q %q", c.tv, c.args, code, stdout.String(), stderr.String())
		}
	}
}

// With no TV set up, beam-core tv is an LG TV's, as beam is.
func TestHalfWithNoTV(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_TV", "")
	var stdout, stderr bytes.Buffer
	b := &beam{argv: []string{"frob"}, stdout: &stdout, stderr: &stderr, half: true}
	if code := b.tvHalf(context.Background(), []string{"frob"}); code != 1 || stdout.String() != "" ||
		stderr.String() != "lgtv: unknown command 'frob'; see: beam tv --help\n" {
		t.Errorf("exit %d, %q %q", code, stdout.String(), stderr.String())
	}
}

func TestDeclinedWithoutTheBashBeam(t *testing.T) {
	sandbox(t, "")
	got := handedOver(t)
	var stderr bytes.Buffer
	b := &beam{argv: []string{"apps"}, script: filepath.Join(t.TempDir(), "missing"), stderr: &stderr}
	if code := b.declined(); code != 127 || len(*got) != 0 || !strings.Contains(stderr.String(), "isn't in the Go beam yet") {
		t.Errorf("exit %d, %q, handed over %q", code, stderr.String(), *got)
	}
}

func TestJQ(t *testing.T) {
	o := py.NewObject().Set("a", "x\u0001\u007f\"\\\n\té/").Set("b", []any{}).Set("c", py.NewObject()).
		Set("d", []any{py.Number("12"), true, nil}).Set("e", py.NewObject().Set("f", false))
	want := "{\n  \"a\": \"x\\u0001\\u007f\\\"\\\\\\n\\té/\",\n  \"b\": [],\n  \"c\": {},\n  \"d\": [\n    12,\n    true,\n" +
		"    null\n  ],\n  \"e\": {\n    \"f\": false\n  }\n}\n"
	if got := jqDump(o); got != want {
		t.Errorf("jqDump = %q, want %q", got, want)
	}
}

func TestStatusHelpers(t *testing.T) {
	for in, want := range map[string]bool{"Active": false, "Active Standby": true, "Screen Off": false,
		"screen off": false, "SUSPEND": true, "off": true, "Power Off": true, "offline": false, "": false} {
		if got := !powerOn(in); got != want {
			t.Errorf("%q is off: %v", in, got)
		}
	}
	for in, want := range map[string]any{"12": py.Number("12"), "007": py.Number("7"), "0": py.Number("0"),
		"?": nil, "": nil, "1.5": nil} {
		if got := num(in); got != want {
			t.Errorf("num(%q) = %v, want %v", in, got, want)
		}
	}
}

// A command Go does gets its line in the log, as the bash beam writes it; one it hands over
// is the bash beam's to log.
func TestMainLogsTheCommand(t *testing.T) {
	home := sandbox(t, "BEAM_TV_living=\"lg 127.0.0.1 mac=aa:bb:cc:dd:ee:ff\"\n")
	got := handedOver(t)
	log := filepath.Join(home, "state", "beam", "beam.log")
	stderr := os.Stderr
	devnull, _ := os.Open(os.DevNull)
	os.Stderr = devnull
	code := Main([]string{"vol", "https://x.test/?token=SECRET"})
	os.Stderr = stderr
	if len(*got) != 0 {
		t.Skipf("handed over %q", *got)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	line := string(b)
	if !regexp.MustCompile(`^\S+ beam-core (INFO|ERROR) \[\d+\] vol: exit `+regexp.QuoteMeta(strconv.Itoa(code))+` in \d+\.\d\ds`).MatchString(line) ||
		strings.Contains(line, "SECRET") || strings.Count(line, "\n") != 1 {
		t.Errorf("log: %q", line)
	}
}

// A broken install (no bash beam to hand a command to) logs the command's words, never its
// arguments
func TestBrokenInstallLogsTheVerbOnly(t *testing.T) {
	home := sandbox(t, "")
	t.Setenv("BEAM_SCRIPT", filepath.Join(home, "no-such-beam"))
	stderr := os.Stderr
	devnull, _ := os.Open(os.DevNull)
	os.Stderr = devnull
	code := Main([]string{"cast", "/home/me/secret film.mkv"})
	os.Stderr = stderr
	b, _ := os.ReadFile(filepath.Join(home, "state", "beam", "beam.log"))
	if code != 127 || strings.Contains(string(b), "secret") || !strings.Contains(string(b), "] cast: exit 127") {
		t.Errorf("exit %d, log %q", code, b)
	}
}

// takeSignals makes SIGINT and SIGHUP count in this test, though the tests' run may have them
// ignored (a script's background has the first, nohup the second), which beam would respect.
// They come on the channel it returns too.
func takeSignals(t *testing.T) <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(ch) })
	return ch
}

// A signal caught before last is called counts, read by then or not; with none, the context
// goes on until stop.
func TestTheLastSignalCounts(t *testing.T) {
	for range 200 {
		ctx, c := untilSignal(context.Background())
		c.ch <- os.Interrupt
		c.last()
		var g gotSignal
		if !errors.As(context.Cause(ctx), &g) || g.sig != syscall.SIGINT {
			t.Fatalf("caught, then dropped: %v", context.Cause(ctx))
		}
		c.stop()
	}
	ctx, c := untilSignal(context.Background(), os.Interrupt)
	c.last()
	c.last()
	if ctx.Err() != nil {
		t.Error("ended with no signal")
	}
	c.stop()
	if ctx.Err() == nil {
		t.Error("not ended")
	}
}

// signalled sends this process a SIGINT as a command's last step, and returns once it has been
// caught: whoever ran the command finds it finished well, and a signal waiting.
func signalled(t *testing.T) {
	ch := takeSignals(t)
	syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Error("no signal came")
	}
}

// lateTV's commands end well, with a Ctrl-C as they do.
type lateTV struct {
	bareTV
	t *testing.T
}

func (l lateTV) Pipe(context.Context, io.Reader, io.Writer) error  { signalled(l.t); return nil }
func (l lateTV) Remote(context.Context, *os.File, io.Writer) error { signalled(l.t); return nil }
func (l lateTV) SearchYouTube(context.Context, string) (string, error) {
	signalled(l.t)
	return "found", nil
}

// A Ctrl-C as a command ends is never caught and dropped: beam ends by it, so that a loop
// running beam stops.
func TestCtrlCAsACommandEnds(t *testing.T) {
	for name, run := range map[string]func(c *command) int{
		"pipe":   func(c *command) int { return c.pipe(context.Background()) },
		"remote": func(c *command) int { return c.remote(context.Background()) },
		"search": func(c *command) int { return c.searchOnTV(context.Background(), "rain") },
		// any command for a TV over HDMI-CEC, which catches them for all it does
		"cec": func(c *command) int {
			return c.stoppably(context.Background(), func(context.Context) int { signalled(t); return 0 })
		},
	} {
		for i := range 50 {
			var out, errOut bytes.Buffer
			c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "lg", drv: fakeDriver{s: lateTV{t: t}}}
			if code := run(c); code != 130 || c.endBy != syscall.SIGINT || out.Len()+errOut.Len() != 0 {
				t.Fatalf("%s, run %d: exit %d, to end by %v; %q %q", name, i, code, c.endBy, out.String(), errOut.String())
			}
		}
	}
}

// What a command that was stopped leaves Main to do: end by the signal. Not by SIGPIPE, which
// only gives the exit code, and not for a context that something else ended.
func TestStopped(t *testing.T) {
	takeSignals(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE} {
		ctx, catching := untilSignal(context.Background(), sig)
		inner, cancel := context.WithCancel(ctx)
		syscall.Kill(os.Getpid(), sig)
		select {
		case <-inner.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("%v didn't end it", sig)
		}
		endBy := sig
		if sig == syscall.SIGPIPE {
			endBy = 0
		}
		b := &beam{}
		if code := b.stopped(inner); code != 128+int(sig) || b.endBy != endBy {
			t.Errorf("%v: exit %d, to end by %v", sig, code, b.endBy)
		}
		cancel()
		catching.stop()
	}
	ctx, catching := untilSignal(context.Background(), syscall.SIGINT)
	catching.stop()
	b := &beam{}
	if code := b.stopped(ctx); code != 130 || b.endBy != 0 {
		t.Errorf("with no signal: exit %d, to end by %v", code, b.endBy)
	}
}

// The first SIGINT cancels the context and is the last one caught: a second goes to its
// default handler, and ends beam even when what runs didn't stop for the first. A child
// process (this test, run again) waits on regardless after the first.
func TestASecondCtrlCEndsBeamOutright(t *testing.T) {
	if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
		ctx, catching := untilSignal(context.Background(), os.Interrupt)
		defer catching.stop()
		fmt.Println("ready")
		<-ctx.Done()
		fmt.Println("cancelled")
		time.Sleep(time.Minute) // a step that doesn't stop
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("ready")
	send(syscall.SIGINT)
	next("cancelled")
	select {
	case err := <-exited():
		t.Fatalf("the first SIGINT ended it: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	send(syscall.SIGINT)
	endedBy(t, exited(), syscall.SIGINT)
}

// One Ctrl-C goes to a whole pipeline: whoever read beam is gone, and beam gets it too, before
// or after it has noticed. It mustn't end beam in its clean-up; the next one does.
func TestTheSignalThatTookTheReader(t *testing.T) {
	if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
		r, w, err := os.Pipe()
		if err != nil {
			os.Exit(3)
		}
		r.Close()
		b := &beam{stdout: w, stderr: io.Discard}
		b.stoppably(context.Background(), func(ctx context.Context) int {
			fmt.Fprintln(b.stdout, "nobody reads this")
			<-ctx.Done()
			fmt.Println("cancelled")
			time.Sleep(time.Minute) // a clean-up that takes its time
			return 0
		})
		os.Exit(0)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		next, send, exited := signalChild(t)
		next("cancelled")
		send(sig)
		select {
		case err := <-exited():
			t.Fatalf("the first %v ended it: %v", sig, err)
		case <-time.After(300 * time.Millisecond):
		}
		send(sig)
		endedBy(t, exited(), sig)
	}
}

// A remote or a pipe on an HDMI-CEC TV catches the signals twice over (stoppably, and its
// own). One signal reaches both, so the inner one may see it once the outer has already ended
// the context: it's still the first, and beam has its clean-up to do.
func TestOneSignalCaughtTwice(t *testing.T) {
	if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
		outer, end := context.WithCancelCause(context.Background())
		end(gotSignal{syscall.SIGTERM})
		_, inner := untilSignal(outer, syscall.SIGTERM)
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-inner.read
		fmt.Println("cleaned up")
		os.Exit(0)
	}
	next, _, _ := signalChild(t)
	next("cleaned up")
}

// signalChild runs this test again as a child process, with BEAM_TEST_SIGNAL_CHILD=1. next
// reads its output up to a line, send signals it, and exited waits for its end from then on.
func signalChild(t *testing.T) (next func(string), send func(os.Signal), exited func() <-chan error) {
	t.Helper()
	sandbox(t, "")
	takeSignals(t)
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "BEAM_TEST_SIGNAL_CHILD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	lines := bufio.NewScanner(out)
	next = func(want string) {
		t.Helper()
		for lines.Scan() {
			if lines.Text() == want {
				return
			}
		}
		t.Fatalf("no %q from the child", want)
	}
	ended := make(chan error, 1)
	var once sync.Once
	return next, func(sig os.Signal) { cmd.Process.Signal(sig) }, func() <-chan error {
		once.Do(func() { go func() { ended <- cmd.Wait() }() })
		return ended
	}
}

// endedBy is whether a child process ends now, and by this signal.
func endedBy(t *testing.T, exited <-chan error, sig syscall.Signal) {
	t.Helper()
	select {
	case err := <-exited:
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("exit: %v", err)
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != sig {
			t.Errorf("not ended by %v: %v", sig, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%v didn't end it", sig)
	}
}
