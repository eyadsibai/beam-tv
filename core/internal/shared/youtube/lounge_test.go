package youtube

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestEventsJoinPiecesSplitOverLines(t *testing.T) {
	text := "12\n[[0,[\"c\",\"SID1\"]],\n[1,[\"S\",\"GS1\"]]]\n30\n[[2,[\"onStateChange\",{\"state\":\"1\"}]]]\n"
	var got []string
	Events(LinesOf(text), func(e Event) bool {
		got = append(got, py.ValueRepr([]any{py.Number(strconv.Itoa(e.N)), e.Name, e.Data}))
		return true
	})
	want := []string{"[0, 'c', 'SID1']", "[1, 'S', 'GS1']", "[2, 'onStateChange', {'state': '1'}]"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestUUIDs(t *testing.T) {
	// uuid.uuid5(uuid.NAMESPACE_DNS, "host.lgtv"), as Python makes it
	if got, want := UUID5DNS("host.lgtv"), "33d49976-69e3-5e38-8747-ca4d34d05f11"; got != want {
		t.Errorf("UUID5DNS = %q", got)
	}
	a, b := UUID4(), UUID4()
	if a == b || len(a) != 36 || a[14] != '4' {
		t.Errorf("UUID4: %q %q", a, b)
	}
}

// fakeLounge is YouTube's lounge for a test: it binds, takes setPlaylist, and says the
// video it was told plays. Lounge points at it until the test ends. It returns what it
// was told so far, as a copy.
func fakeLounge(t *testing.T) func() []string {
	var told []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case r.URL.Path == "/pairing/get_lounge_token_batch":
			w.Write([]byte(`{"screens": [{"loungeToken": "tok-` + r.PostForm.Get("screen_ids") + `"}]}`))
		case r.URL.Path == "/bc/bind" && r.URL.Query().Get("RID") == "1":
			w.Write([]byte("40\n[[0,[\"c\",\"SID1\"]],\n[1,[\"S\",\"GS1\"]]]\n"))
		case r.URL.Path == "/bc/bind" && r.URL.Query().Get("RID") == "rpc":
			mu.Lock()
			vid := ""
			if len(told) > 0 {
				vid = told[len(told)-1]
			}
			mu.Unlock()
			w.Write([]byte("60\n[[2,[\"nowPlaying\",{\"videoId\":\"" + vid + "\",\"state\":\"1\"}]]]\n"))
		case r.URL.Path == "/bc/bind":
			mu.Lock()
			told = append(told, r.PostForm.Get("req0_videoId"))
			mu.Unlock()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := Lounge
	Lounge = srv.URL
	t.Cleanup(func() { Lounge = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(told)
	}
}

func TestPlayOn(t *testing.T) {
	told := fakeLounge(t)
	ok, err := PlayOn("screen-1", "Beam", "dQw4w9WgXcQ", 0, time.Now().Add(5*time.Second), func() { t.Error("told twice") })
	if got := told(); !ok || err != nil || !slices.Equal(got, []string{"dQw4w9WgXcQ"}) {
		t.Errorf("PlayOn: %v %v, told %q", ok, err, got)
	}
	// a lounge that isn't there: urllib's words, never the link
	Lounge = "http://127.0.0.1:9/api/lounge"
	if _, err := PlayOn("screen-1", "Beam", "dQw4w9WgXcQ", 0, time.Now().Add(time.Second), func() {}); err == nil ||
		!strings.HasPrefix(err.Error(), "<urlopen error ") || strings.Contains(err.Error(), "127.0.0.1:9") {
		t.Errorf("no lounge: %v", err)
	}
}

// PlayOnce begins no request once it's given up on: the video isn't sent after the bind.
func TestPlayOnceGivenUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var told []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		told = append(told, r.URL.Path+" "+r.URL.Query().Get("RID"))
		mu.Unlock()
		switch r.URL.Path {
		case "/pairing/get_lounge_token_batch":
			w.Write([]byte(`{"screens": [{"loungeToken": "tok"}]}`))
		case "/bc/bind":
			cancel() // given up on while it binds
			w.Write([]byte(`[[0,["c","SID1","",8]],[1,["S","GS1"]]]`))
		}
	}))
	defer srv.Close()
	old := Lounge
	Lounge = srv.URL
	defer func() { Lounge = old }()
	err := PlayOnce(ctx, "screen-1", "dQw4w9WgXcQ", 0)
	mu.Lock()
	defer mu.Unlock()
	if !errors.Is(err, context.Canceled) || !slices.Equal(told, []string{"/pairing/get_lounge_token_batch ", "/bc/bind 0"}) {
		t.Error(err, told)
	}
}
