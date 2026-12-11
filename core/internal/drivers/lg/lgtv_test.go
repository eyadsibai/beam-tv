package lg

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/wol"
)

// python runs a script with Beam's modules importable, input as JSON on stdin, and
// returns its JSON output; the test skips without python3.
func python(t *testing.T, script string, input any) any {
	t.Helper()
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../../.local/share/beam")
	in, _ := json.Marshal(input)
	cmd := exec.Command(exe, "-I", "-c", "import sys; sys.path.insert(0, "+py.Repr(share)+")\n"+script)
	cmd.Stdin = bytes.NewReader(in)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+t.TempDir(), "XDG_STATE_HOME="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python3: %v", err)
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("python3's output: %v: %s", err, out)
	}
	return v
}

func TestLoungeEventsJoinPiecesSplitOverLines(t *testing.T) {
	text := "12\n[[0,[\"c\",\"SID1\"]],\n[1,[\"S\",\"GS1\"]]]\n30\n[[2,[\"onStateChange\",{\"state\":\"1\"}]]]\n"
	var got []string
	loungeEvents(linesOf(text), func(e loungeEvent) bool {
		got = append(got, py.ValueRepr([]any{py.Number(itoa(e.n)), e.name, e.data}))
		return true
	})
	want := []string{"[0, 'c', 'SID1']", "[1, 'S', 'GS1']", "[2, 'onStateChange', {'state': '1'}]"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestPythonCompatibleHelpers(t *testing.T) {
	links := []string{"https://youtu.be/dQw4w9WgXcQ?t=1", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=2",
		"https://youtube.com/shorts/abcdefghijk", "dQw4w9WgXcQ", "https://example.com/x?token=abc", "short", "",
		"https://www.youtube.com/playlist?list=PLabc", "https://youtube.com/@someone?si=x", "https://m.youtube.com/channel/UCx",
		"https://www.youtube.com/feed/subscriptions", "https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDx",
		"HTTPS://YOUTU.BE/", "https://example.com/?u=youtube.com/@x", "https://www.youtube.com/watch?v=dQw4w9W",
		"https://www.youtube.com/embed/videoseries?list=PLabc", "https://www.youtube.com/@chan?dev=abcdefghijk"}
	nums := []string{"1", " 2 ", "-3", "1_0", "+4", "x", "1.5", "", "٣", "_1"}
	floats := []string{"0.3", " 2 ", "1e3", "inf", "nan", "x", "1_0.5", "-0", ".5", "5."}
	want := python(t, `
import json, sys, uuid
import tvcommon
links, nums, floats = json.load(sys.stdin)
def yt(s):
    try:
        return tvcommon.parse_youtube_id(s)
    except ValueError as e:
        return "error: " + str(e)
def num(f, s):
    try:
        v = f(s)
        return v if v == v and abs(v) != float("inf") else str(v)
    except ValueError:
        return None
print(json.dumps([[yt(s) for s in links], [num(int, s) for s in nums], [num(float, s) for s in floats],
                  str(uuid.uuid5(uuid.NAMESPACE_DNS, "host.lgtv")), tvcommon.wol_packet("aa:BB-cc.dd:ee:ff").hex()]))`,
		[]any{links, nums, floats}).([]any)
	var ids []any
	for _, s := range links {
		id, err := parseYoutubeID(s)
		if err != nil {
			id = "error: " + err.Error()
		}
		ids = append(ids, id)
	}
	var ints, fls []any
	for _, s := range nums {
		if n, ok := pyInt(s); ok {
			ints = append(ints, float64(n))
		} else {
			ints = append(ints, nil)
		}
	}
	for _, s := range floats {
		f, ok := pyFloat(s)
		switch {
		case !ok:
			fls = append(fls, nil)
		case f < -1e308:
			fls = append(fls, "nan")
		case f > 1e308:
			fls = append(fls, "inf")
		default:
			fls = append(fls, f)
		}
	}
	packet, _ := wol.Packet("aa:BB-cc.dd:ee:ff")
	got := []any{ids, ints, fls, uuid5DNS("host.lgtv"), hexOf(packet)}
	gj, _ := json.Marshal(normalize(got))
	wj, _ := json.Marshal(normalize(want))
	if string(gj) != string(wj) {
		t.Errorf("\n go     %s\n python %s", gj, wj)
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	var s strings.Builder
	for _, c := range b {
		s.WriteByte(digits[c>>4])
		s.WriteByte(digits[c&15])
	}
	return s.String()
}

// normalize turns +Inf into "inf", as python3's output is read back.
func normalize(v any) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = normalize(x)
		}
		return out
	case float64:
		if t > 1e308 {
			return "inf"
		}
	}
	return v
}

// What was on before is kept per TV: the configured one by name, an LGTV_HOST elsewhere
// by its address, and with no LG TV set up under "lg".
func TestPreviousIsPerTV(t *testing.T) {
	t.Setenv("LGTV_HOST", "")
	living := tvConf{"living", "192.0.2.5", ""}
	if k := living.previous().Key; k != "living" {
		t.Errorf("the configured TV: %q", k)
	}
	if k := (tvConf{}).previous().Key; k != "lg" {
		t.Errorf("none set up: %q", k)
	}
	t.Setenv("LGTV_HOST", "192.0.2.5")
	if k := living.previous().Key; k != "living" {
		t.Errorf("LGTV_HOST at the configured TV: %q", k)
	}
	t.Setenv("LGTV_HOST", "192.0.2.9")
	if k := living.previous().Key; k != "@192.0.2.9" {
		t.Errorf("LGTV_HOST elsewhere: %q", k)
	}
}

func TestPaths(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for in, want := range map[string]string{"tv.jpg": "tv.jpg", "./a//b.png": "a/b.png", "~/x.png": "/home/u/x.png",
		"/a/./b/": "/a/b", "": "."} {
		if got := pathStr(expandUser(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"a.PNG": ".PNG", ".png": "", "a.": "", "dir.d/x": "", "x.tar.jpg": ".jpg"} {
		if got := suffix(in); got != want {
			t.Errorf("suffix(%q) = %q, want %q", in, got, want)
		}
	}
}

// pipe says {"power": "off"} first when the TV doesn't take a connection, and nothing
// when there's no TV to ask.
func TestPipeSaysAtOnceTheTVIsOff(t *testing.T) {
	t.Setenv("LGTV_HOST", "")
	var out strings.Builder
	sayIfOff(&out, tvConf{})
	if out.String() != "" {
		t.Errorf("no TV: %q", out.String())
	}
	sayIfOff(&out, tvConf{"living", "127.77.77.77", ""}) // nothing listens there
	t.Setenv("LGTV_HOST", "127.77.77.78")
	sayIfOff(&out, tvConf{})
	if want := "{\"power\": \"off\"}\n{\"power\": \"off\"}\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
}

// A server that takes the connection and doesn't answer in time is Python's bare
// TimeoutError (listen again), not a URLError.
func TestOpenURLHeaderTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	_, err = openURL("http://"+ln.Addr().String()+"/", nil, nil, 200*time.Millisecond)
	if ue, ok := err.(urlError); !ok || !ue.headerTimeout {
		t.Errorf("err = %#v", err)
	}
}

func TestDevmodeURLFromTheEnvironment(t *testing.T) {
	t.Setenv("LGTV_DEVMODE_URL", "")
	if got := devmodeCheck(); got != "https://developer.lge.com/secure/CheckDevModeSession.dev" {
		t.Errorf("default check URL: %s", got)
	}
	t.Setenv("LGTV_DEVMODE_URL", "http://127.0.0.1:1817/")
	if got, want := devmodeReset(), "http://127.0.0.1:1817/secure/ResetDevModeSession.dev"; got != want {
		t.Errorf("reset URL: %s, want %s", got, want)
	}
}
