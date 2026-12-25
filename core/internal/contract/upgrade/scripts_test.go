//go:build linux

package upgrade

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// lines are what's in people's scripts and crontabs: beam by its old name, with its old
// variables. They're run in this order, in two homes that are the same but for the program.
var lines = []string{
	"beam version",
	"beam tv host",
	"BEAM_TV=bed beam tv host",
	"BEAM_TV=nosuch beam tv host",
	"BEAM_TV= beam tv host",
	"export BEAM_TV=bed; beam -t living tv host; beam tv host",
	"BEAM_TV_den='dlna 127.0.0.4' BEAM_TV=den beam tv host",
	"BEAM_TV_HOST=127.0.0.5 beam tv host",
	"beam tvs",
	"beam tvs --json",
	"beam speakers --json",
	"BEAM_SPEAKER=nosuch beam vol 5",
	"BEAM_SONOS=nosuch beam sonos",
	"beam scenes",
	"beam status",
	"beam status --json",
	"BEAM_TV=bed beam status --json",
	"beam vol 20; beam vol; beam vol +5; beam vol",
	"beam mute; beam unmute",
	"beam vol loud",
	"v=$(beam vol 2>&1) && echo \"it says $v\"",
	"if beam status >/dev/null 2>&1; then echo on; else echo off; fi",
	"beam tvs | head -1",
	"set -e; beam quiet; echo done",
	"BEAM_TV=bed beam quiet",
	"BEAM_DEBUG=1 beam vol >/dev/null",
	"BEAM_LOG_DEBUG=1 BEAM_LOG_MAX=1000 beam vol",
	"BEAM_WEB_PORT=no beam web",
	"BEAM_LIBRARY_x='jellyfin http://127.0.0.1:9' beam library list --json",
	"BEAM_VIDEO_DIRS=/nowhere cast videos",
	"BEAM_APPS='netflix' beam apps --json",
	"beam library list --json",
	"beam library recent",
	"beam tv button HOME",
	"beam app netflix",
	"beam tv pause",
	"beam use bed; beam tv host; beam use living",
	"beam use nosuch",
	"beam nosuch",
	"beam tv nosuch",
	"beam cast status",
	"beam cast status --json",
	"cast status --json",
	"cast play /nowhere/film.mp4",
	"cast stop",
	"cast nosuch",
	"tv-screen status",
	"beam --complete tvs",
	"beam tv off --in 45m",
	"beam tv off --cancel",
	"beam tv off --in never",
	"beam mcp < ask | jq -c '[.result.tools[]|{(.name): true}]|add'", // by name: a new tool may stand between them
	"beam mcp nosuch",
	"beam web --port x",
	"beam doctor >/dev/null 2>&1",
	// Help and usage have new words. The exit codes are the same
	"beam >/dev/null 2>&1",
	"beam --help >/dev/null",
	"beam tv --help >/dev/null",
	"beam mpris --help >/dev/null",
	"dlna >/dev/null",
	"beam settings nosuch 2>/dev/null",
	"beam settings migrate 2>/dev/null",
	"beam off; beam status --json | jq .tv; beam on",
}

// known is the one thing that a line's output says in another way since, and nothing else in it may differ.
var known = map[string]struct{ was, now *regexp.Regexp }{
	"beam version": {regexp.MustCompile(`stdout: Beam v\S+`), regexp.MustCompile(`stdout: Rimokon (v|devel-)\S+`)},
	"beam tv off --in 45m": {regexp.MustCompile(`\(cancel: beam -t living tv off --cancel\)`),
		regexp.MustCompile(`\(cancel: rimokon -t living tv off --cancel\)`)},
}

// asKnown has the same words for a line's known change in what both said. ok is false when either
// doesn't say it once: then it isn't the known change.
func asKnown(line, was, now string) (a, b string, ok bool) {
	k, is := known[line]
	if !is {
		return was, now, true
	}
	once := func(re *regexp.Regexp, text string) bool { return len(re.FindAllString(text, -1)) == 1 }
	return k.was.ReplaceAllString(was, "(known)"), k.now.ReplaceAllString(now, "(known)"), once(k.was, was) && once(k.now, now)
}

// Ways the lines are run: a script's, and cron's, which has next to nothing in its environment.
var ways = map[string]string{"a script": "", "cron": "from-cron "}

type said struct{ line, text string }

// advice is the new name inside an error: what to run says rimokon now, whichever name was run. A line
// still starts with the name that was run, which programs look for.
var advice = regexp.MustCompile(`(?m)(.)\brimokon\b`)

// say runs each of the lines, and gives what it said with what's this home's own taken out.
func (r *room) say(way string) (all []said) {
	r.t.Helper()
	r.Stub("from-cron", `exec env -i "HOME=$HOME" "PATH=$PATH" "XDG_CONFIG_HOME=$XDG_CONFIG_HOME" "XDG_STATE_HOME=$XDG_STATE_HOME" "XDG_CACHE_HOME=$XDG_CACHE_HOME" "XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR" "NO_PROXY=127.0.0.0/8" BEAM_NO_DISCOVERY=1 BEAM_TEST_NO_WOL=1 LOGNAME=me SHELL=/bin/sh sh -c "$1"`)
	h := r.Home.With("BEAM_TEST_NO_WOL=1")
	for _, line := range lines {
		script := line
		if way != "" {
			script = way + "'" + strings.ReplaceAll(line, "'", `'\''`) + "'"
		}
		res := h.Script(script).Wait()
		text := fmt.Sprintf("exit %d\nstdout: %s\nstderr: %s", res.Code, res.Out, advice.ReplaceAllString(res.Err, "${1}beam"))
		for _, own := range [][2]string{{r.Dir, "~"}, {fmt.Sprintf("%-15s", r.tv.Host()), "THE-TV"}, {r.tv.Host(), "THE-TV"}} {
			text = strings.ReplaceAll(text, own[0], own[1])
		}
		for _, varies := range []string{`127\.0\.0\.1:\d{4,5}`, `\d\d:\d\d(:\d\d)?`, `\(pid \d+\)`} {
			text = regexp.MustCompile(varies).ReplaceAllString(text, "…")
		}
		all = append(all, said{line, text})
	}
	return all
}

// What a script gets from beam is what it got before: the same output, errors (but for the name in their
// advice) and exit codes.
func TestScriptsSeeNoChange(t *testing.T) {
	for name, way := range ways {
		for _, moved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, moved %t", name, moved), func(t *testing.T) {
				if contract.OneLoopback() {
					t.Skip(contract.TwoSimulators)
				}
				was, now := living(t), living2(t)
				now.upgrade()
				if moved {
					now.ok("rimokon", "settings", "move")
				}
				a, b := was.say(way), now.say(way)
				for i := range a {
					var ok bool
					if a[i].text, b[i].text, ok = asKnown(a[i].line, a[i].text, b[i].text); !ok {
						t.Errorf("$ %s\nits known change isn't there:\n%s", a[i].line, changed(a[i].text, b[i].text))
						continue
					}
					if a[i].text == b[i].text {
						continue
					}
					if lost, ok := lostOf(a[i].text, b[i].text); ok {
						if len(lost) > 0 {
							t.Errorf("$ %s\nits JSON lost or changed: %q", a[i].line, lost)
						}
						continue
					}
					t.Errorf("$ %s\n%s", a[i].line, changed(a[i].text, b[i].text))
				}
			})
		}
	}
}

// lostOf is what a script that reads JSON would miss: fields that went or have another value. A new
// field is no change to it. ok is false when they aren't both JSON, or differ around it: other
// commands on the line may say something before and after.
func lostOf(was, now string) (lost []string, ok bool) {
	split := func(text string) (v any, rest string, ok bool) {
		head, out, _ := strings.Cut(text, "\nstdout: ")
		out, err, _ := strings.Cut(out, "\nstderr: ")
		from, to := strings.IndexAny(out, "[{"), strings.LastIndexAny(out, "]}")
		if from < 0 || to < from {
			return nil, "", false
		}
		ok = json.Unmarshal([]byte(out[from:to+1]), &v) == nil
		return v, strings.Join([]string{head, out[:from], out[to+1:], err}, "\x00"), ok
	}
	a, restA, okA := split(was)
	b, restB, okB := split(now)
	if !okA || !okB || restA != restB {
		return nil, false
	}
	var walk func(at string, a, b any)
	walk = func(at string, a, b any) {
		switch a := a.(type) {
		case map[string]any:
			b, is := b.(map[string]any)
			if !is {
				lost = append(lost, at)
				return
			}
			for k, v := range a {
				if _, has := b[k]; !has {
					lost = append(lost, at+"."+k)
				} else {
					walk(at+"."+k, v, b[k])
				}
			}
		case []any:
			b, is := b.([]any)
			if !is || len(b) < len(a) {
				lost = append(lost, at)
				return
			}
			for i := range a {
				walk(fmt.Sprintf("%s[%d]", at, i), a[i], b[i])
			}
		default:
			if a != b {
				lost = append(lost, fmt.Sprintf("%s: %v, now %v", at, a, b))
			}
		}
	}
	walk("", a, b)
	return lost, true
}

// changed is the lines that only one has.
func changed(was, now string) string {
	a, b := strings.Split(was, "\n"), strings.Split(now, "\n")
	var out []string
	for _, l := range a {
		if !slices.Contains(b, l) {
			out = append(out, "- "+l)
		}
	}
	for _, l := range b {
		if !slices.Contains(a, l) {
			out = append(out, "+ "+l)
		}
	}
	return strings.Join(out, "\n")
}

func TestLostOf(t *testing.T) {
	said := func(json string) string { return "exit 0\nstdout: " + json + "\nstderr: " }
	for _, c := range []struct {
		was, now string
		lost     int
	}{
		{`{"screen": {}}`, `{"screen": {}, "new": 1}`, 0},
		{`{"screen": {}}`, `{"screen": {"new": 1}}`, 0},
		{`{"screen": {}}`, `{"screen": null}`, 1},
		{`{"screen": {"on": true}}`, `{"screen": []}`, 1},
		{`{"screen": []}`, `{"screen": null}`, 1},
		{`{"screen": {"on": true}}`, `{"screen": {"on": false}}`, 1},
		{`{"screen": {"on": true}}`, `{"screen": {}}`, 1},
		{"off\n{\"on\": true}\non", "off\n{\"on\": true, \"new\": 1}\non", 0}, // of three commands
		{"off\n{\"on\": true}\non", "off\n{\"new\": 1}\non", 1},
	} {
		if lost, ok := lostOf(said(c.was), said(c.now)); !ok || len(lost) != c.lost {
			t.Errorf("%s, now %s: lost %q, %t", c.was, c.now, lost, ok)
		}
	}
	for _, now := range []string{`{"on": true}`, "of\n{\"on\": true}\non", "off\n{\"on\": true}\nno", "off\non"} {
		if _, ok := lostOf(said("off\n{\"on\": true}\non"), said(now)); ok {
			t.Errorf("%q: taken for the same around the JSON", now)
		}
	}
}

func TestAKnownChangeIsAllThatMayDiffer(t *testing.T) {
	const line = "beam version"
	for _, c := range []struct {
		was, now string
		same     bool
	}{
		{"stdout: Beam v0.12.0\n", "stdout: Rimokon v0.13.0\n", true},
		{"stdout: Beam v0.12.0\n", "stdout: Rimokon devel-6ef84f484e0c+dirty\n", true},
		{"stdout: Beam v0.12.0\n", "stdout: Rimokon v0.13.0 (new)\n", false},
		{"stdout: Beam v0.12.0\n", "stdout: Beam v0.13.0\n", false},
		{"stdout: Beam v0.12.0\n", "stdout: \n", false},
	} {
		a, b, ok := asKnown(line, c.was, c.now)
		if same := ok && a == b; same != c.same {
			t.Errorf("%q, now %q: the same: %t, want %t", c.was, c.now, same, c.same)
		}
	}
	for line := range known {
		if !slices.Contains(lines, line) {
			t.Errorf("%q isn't one of the lines", line)
		}
	}
}

func TestOnlyAdviceMayHaveTheNewName(t *testing.T) {
	const was = "beam: no TV; run: beam setup\nlgtv: see: beam tv --help\n"
	for now, same := range map[string]bool{
		"beam: no TV; run: rimokon setup\nlgtv: see: rimokon tv --help\n":    true,
		"rimokon: no TV; run: rimokon setup\nlgtv: see: rimokon tv --help\n": false,
	} {
		if got := advice.ReplaceAllString(now, "${1}beam") == was; got != same {
			t.Errorf("%q: taken for the same: %t, want %t", now, got, same)
		}
	}
}
