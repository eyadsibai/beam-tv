package lgtv

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// python runs a script with Beam's modules importable, input as JSON on stdin, and
// returns its JSON output; the test skips without python3.
func python(t *testing.T, script string, input any) any {
	t.Helper()
	exe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	share, _ := filepath.Abs("../../../.local/share/beam")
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
		"https://youtube.com/shorts/abcdefghijk", "dQw4w9WgXcQ", "https://example.com/x?token=abc", "short", ""}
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
	packet, _ := wolPacket("aa:BB-cc.dd:ee:ff")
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

// "What was on before" carries over from the Python lgtv: the same file, keys and rules.
func TestPreviousRecords(t *testing.T) {
	cfg, state := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("BEAM_TV", "")
	t.Setenv("LGTV_HOST", "")
	os.MkdirAll(filepath.Join(cfg, "beam"), 0o700)
	os.WriteFile(filepath.Join(cfg, "beam", "config"), []byte("BEAM_TV_living=\"lg 192.0.2.5\"\n"), 0o600)
	noteLaunch("netflix", "com.webos.app.livetv")
	noteLaunch("plex", "netflix")
	data, _ := os.ReadFile(filepath.Join(state, "beam", "lg-previous.json"))
	v, _ := py.Load(data)
	if got := py.Dumps(py.AsObject(py.AsObject(v).Get("living")).Get("plex"), true); !strings.HasPrefix(got, `{"prev": "netflix", "at": `) {
		t.Errorf("plex's record: %s", got)
	}
	st, _ := os.Stat(filepath.Join(state, "beam", "lg-previous.json"))
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	// netflix closes in the background: plex now goes back to what was before netflix
	if got := takePrevious("netflix"); got != "com.webos.app.livetv" {
		t.Errorf("netflix: %q", got)
	}
	if got := takePrevious("plex"); got != "com.webos.app.livetv" {
		t.Errorf("plex: %q", got)
	}
	if got := takePrevious("plex"); got != "" {
		t.Errorf("plex again: %q", got)
	}
	// an LGTV_HOST that isn't the configured TV keeps records of its own
	t.Setenv("LGTV_HOST", "192.0.2.9")
	noteLaunch("netflix", "youtube.leanback.v4")
	data, _ = os.ReadFile(filepath.Join(state, "beam", "lg-previous.json"))
	if !strings.Contains(string(data), `"@192.0.2.9": {"netflix": {"prev": "youtube.leanback.v4"`) {
		t.Errorf("%s", data)
	}
	// a record over 12 hours old is forgotten
	os.WriteFile(filepath.Join(state, "beam", "lg-previous.json"),
		[]byte(`{"@192.0.2.9": {"netflix": {"prev": "x", "at": `+itoa(int(time.Now().Unix())-12*3600-60)+`}}}`), 0o600)
	if got := takePrevious("netflix"); got != "" {
		t.Errorf("an old record: %q", got)
	}
}

func TestScreenshotDecodesAndEncodes(t *testing.T) {
	img := picture(4, 3, func(x, y int) (int, int, int) { return 200, 10 * x, 5 })
	data, err := img.encode("png")
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeScreenshot(data)
	if err != nil || back.w != 4 || back.h != 3 || !bytes.Equal(back.rgb, img.rgb) {
		t.Fatalf("%v %v", back, err)
	}
	if back.brightest() != 200 || looksBlack(back) {
		t.Error("brightest")
	}
	if g := back.gray(0, 0); g != (200*19595+5*7471+0x8000)>>16 {
		t.Errorf("gray %d", g)
	}
	jpg, _ := img.encode("jpeg")
	if !isJPEG(jpg) {
		t.Error("not a JPEG")
	}
	if _, err := decodeScreenshot([]byte("not a picture")); err == nil {
		t.Error("decoded rubbish")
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
