package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// answering is a rimokon whose pipe notes each line in the file "out" beside it, then does what case
// says of it, a shell's: "$n" is its number, "$l" the line, and "sent" says that it was sent.
func answering(t *testing.T, b *Beam, does string) (lines func() []string) {
	t.Helper()
	dir := t.TempDir()
	beam, out := filepath.Join(dir, "beam"), filepath.Join(dir, "out")
	b.Path = func() string { return beam }
	script := `#!/bin/sh
sent() { echo "{\"id\": $n, \"sent\": true}"; }
not() { echo "{\"id\": $n, \"sent\": false$1}"; }
while read -r q l; do
  n="${q#@}"; age="${n#*:}"; n="${n%%:*}"
  case "$age" in *:open) l="$l (open)";; esac
  echo "$l" >>"${0%/*}/out"
  case "$l" in
` + does + `
  *) sent;;
  esac
done
`
	if err := os.WriteFile(beam, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return func() []string {
		data, _ := os.ReadFile(out)
		return strings.Fields(strings.ReplaceAll(strings.ReplaceAll(string(data), " ", "_"), "\n", " "))
	}
}

func lgTV(t *testing.T) (*fake, *Beam) {
	t.Helper()
	t.Setenv("BEAM_TEST_KEY_WAIT", "60")
	f, b := newFake(t)
	f.set("living", "", "")
	shown(t, b)
	return f, b
}

// press is what the page was told of a request: "" when it went.
func press(t *testing.T, do func(object) (answer, error), body object) string {
	t.Helper()
	a, err := do(body)
	if err != nil {
		t.Fatal(err)
	}
	if a.ok != (a.msg == "") {
		t.Errorf("ok %v, and it says %q", a.ok, a.msg)
	}
	return a.msg
}

func ago(d time.Duration) json.Number { return json.Number(fmt.Sprint(time.Now().Add(-d).UnixMilli())) }

// The page is told "ok" only once the pipe says that the TV has the key, or the text.
func TestOkMeansSent(t *testing.T) {
	_, b := lgTV(t)
	lines := answering(t, b, `
  key_UP|"key UP") not;;
  "key DOWN") not ', "why": "volume limit is 25 right now"';;
  "key LEFT") exit 1;;
  "text lost") not;;
  "text gone") exit 1;;
  "text half") sent; read -r q l; echo "$l" >>"${0%/*}/out"; exit 1;;`)
	for _, c := range []struct {
		do   func(object) (answer, error)
		body object
		want string
	}{
		{b.key, object{"key": "ok"}, ""},
		{b.key, object{"key": "up"}, silent},
		{b.key, object{"key": "down"}, "volume limit is 25 right now"},
		{b.key, object{"key": "left"}, silent},
		{b.key, object{"key": "right"}, ""}, // over a new pipe
		{b.typeText, object{"text": "hi", "enter": true}, ""},
		{b.typeText, object{"text": "lost", "enter": true}, silent},
		{b.typeText, object{"text": "gone", "enter": true}, silent},
		{b.typeText, object{"text": "half", "enter": true}, enterLost},
	} {
		if got := press(t, c.do, c.body); got != c.want {
			t.Errorf("%v: the page is told %q, want %q", c.body, got, c.want)
		}
	}
	want := []string{"key_ENTER", "key_UP", "key_DOWN", "key_LEFT", "key_RIGHT", "text_hi", "enter", "text_lost", "text_gone", "text_half", "enter"}
	if got := lines(); !slices.Equal(got, want) {
		t.Errorf("the pipe got %q, want %q", got, want)
	}
}

// One at a time, in the order they came. A press that waits too long is dropped, and never comes; text
// waits as long as it must. A press that waited for a command, not for the TV, says so.
func TestPressesTakeTurns(t *testing.T) {
	f, b := lgTV(t)
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	lines := answering(t, b, `
  "text slow") while ! [ -e "${0%/*}/go" ]; do sleep 0.05; done; sent;;`)
	told := make(chan string, 4)
	next := func(do func(object) (answer, error), body object) {
		go func() { told <- press(t, do, body) }()
		time.Sleep(100 * time.Millisecond)
	}
	next(b.typeText, object{"text": "slow"})
	next(b.key, object{"key": "up"})
	next(b.typeText, object{"text": "after"})
	if got := <-told; got != silent {
		t.Errorf("a key behind text that takes long: %q", got)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(b.Path()), "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := <-told; got != "" {
			t.Errorf("text: %q", got)
		}
	}
	if got := press(t, b.key, object{"key": "down", "at": ago(5 * time.Second)}); got != silent {
		t.Errorf("a key that's late when it comes: %q", got)
	}

	t.Setenv("BEAM_TEST_KEY_WAIT", "60")
	run := b.run1
	b.run1 = func(argv []string, d time.Duration, in string) (bool, string) {
		if slices.Contains(argv, "pause") {
			time.Sleep(300 * time.Millisecond)
		}
		return run(argv, d, in)
	}
	next(b.media, object{"cmd": "pause"})
	next(b.key, object{"key": "left"})
	for range 2 {
		if got := <-told; got != "" {
			t.Errorf("a key behind a command: %q", got)
		}
	}
	press(t, b.key, object{"key": "right"})
	want := []string{"text_slow", "text_after", "key_LEFT_(open)", "key_RIGHT"}
	if got := lines(); !slices.Equal(got, want) {
		t.Errorf("the pipe got %q, want %q", got, want)
	}
	_ = f
}

// What waits for a TV isn't sent to the one picked meanwhile.
func TestAnotherTVGetsNoneOfIt(t *testing.T) {
	_, b := lgTV(t)
	lines := answering(t, b, `
  "text slow") sleep 60;;`)
	told := make(chan string, 2)
	go func() { told <- press(t, b.typeText, object{"text": "slow"}) }()
	time.Sleep(200 * time.Millisecond)
	go func() { told <- press(t, b.key, object{"key": "up"}) }()
	time.Sleep(200 * time.Millisecond)
	b.forgetTV()
	for range 2 {
		select {
		case got := <-told:
			if got != switched {
				t.Errorf("told %q", got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("it still waits")
		}
	}
	if got := lines(); !slices.Equal(got, []string{"text_slow"}) {
		t.Errorf("the pipe got %q", got)
	}
}

// A pipe that says nothing is ended: whatever it still had can't come later.
func TestASilentPipeIsEnded(t *testing.T) {
	_, b := lgTV(t)
	t.Setenv("BEAM_TEST_KEY_WAIT", "0")
	answering(t, b, `
  "key UP") sleep 60;;`)
	made := time.Now()
	told := make(chan string, 1)
	go func() {
		how, _ := b.sendPipe("key UP", turn{made: made, queue: newQueue()})
		told <- fmt.Sprint(how)
	}()
	time.Sleep(200 * time.Millisecond)
	b.mu.Lock()
	p := b.pipe
	b.mu.Unlock()
	select {
	case got := <-told:
		if got != fmt.Sprint(notSent) {
			t.Errorf("it's %s", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it still waits for the answer")
	}
	select {
	case <-p.ended:
	case <-time.After(10 * time.Second):
		t.Error("the pipe still runs")
	}
}

// Presses of volume that waited together are one command, and a press too late is told as any other.
func TestVolumePresses(t *testing.T) {
	_, b := lgTV(t)
	b.run1 = nil
	dir := t.TempDir()
	beam := filepath.Join(dir, "beam")
	b.Path = func() string { return beam }
	script := "#!/bin/sh\necho \"$* $BEAM_PRESS\" >>\"${0%/*}/out\"\ncase \"$*\" in *down) echo 'beam: x' >&2; echo 'beam: not sent, the TV is taking too long' >&2; exit 1;; esac\n"
	if err := os.WriteFile(beam, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := press(t, b.volume, object{"step": "up", "times": json.Number("3")}); got != "" {
		t.Errorf("up: %q", got)
	}
	if got := press(t, b.volume, object{"step": "down"}); got != silent {
		t.Errorf("down, too late: %q", got)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "out"))
	if got := strings.Split(strings.TrimSpace(string(data)), "\n"); len(got) != 2 || !strings.HasPrefix(got[0], "vol up ") ||
		!strings.HasSuffix(got[0], "x3") || !strings.HasPrefix(got[1], "vol down ") || !strings.HasSuffix(got[1], "x1") {
		t.Errorf("it ran %q", got)
	}
	for _, bad := range []object{{"step": "up", "times": json.Number("0")}, {"step": "up", "times": "2"}, {"step": "up", "times": json.Number("1000")},
		{"mute": true, "at": "now"}, {"step": "up", "at": json.Number("1.5")}} {
		if _, err := b.volume(bad); err == nil {
			t.Errorf("%v is taken", bad)
		}
	}
}

// A page that was open before says neither when a key was pressed nor how often: all it sends goes, as it did.
func TestAnOlderPagesPressesGo(t *testing.T) {
	f, b := lgTV(t)
	lines := answering(t, b, "")
	told := make(chan string, 12)
	for range 5 { // side by side, as it sends them
		go func() { told <- press(t, b.key, object{"key": "up"}) }()
		go func() { told <- press(t, b.volume, object{"step": "up"}) }()
	}
	for range 10 {
		if got := <-told; got != "" {
			t.Errorf("the page is told %q", got)
		}
	}
	if got := press(t, b.media, object{"cmd": "pause"}) + press(t, b.typeText, object{"text": "hi", "enter": true}); got != "" {
		t.Errorf("the page is told %q", got)
	}
	if got, want := lines(), []string{"key_UP", "key_UP", "key_UP", "key_UP", "key_UP", "text_hi", "enter"}; !slices.Equal(got, want) {
		t.Errorf("the pipe got %q", got)
	}
	ran := strings.Join(f.ran, "\n")
	if strings.Count(ran, "vol up") != 5 || strings.Count(ran, "tv pause") != 1 {
		t.Errorf("it ran\n%s", ran)
	}
}
