package dlna

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

// Wrap the existing fake AVTransport in real loopback HTTP so the Player
// sends its ordinary SOAP requests. Its fetch callback records a local
// fixture URL without making another network request.
func postWakePlayer(t *testing.T, playFault bool) (*Player, *simkit.Player, <-chan string) {
	t.Helper()
	fixture := simkit.NewPlayer("127.0.0.1")
	t.Cleanup(fixture.Close)
	fetched := make(chan string, 4)
	fixture.Get = func(ctx context.Context, local string) int {
		select {
		case fetched <- local:
		case <-ctx.Done():
		}
		return http.StatusOK
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, "fixture request failed", http.StatusBadRequest)
			return
		}
		action := simkit.SOAPAction(req)
		code, response := fixture.Do(action, string(body))
		if playFault && action == "Play" && code == http.StatusOK {
			// LG can answer 500 after accepting Play and starting the video.
			code, response = http.StatusInternalServerError, simkit.Fault(701, "Transition not available")
		}
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(code)
		io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)
	return &Player{ctrl: server.URL}, fixture, fetched
}

var postWakeClip = Video{URL: "http://127.0.0.1:9/fixture.mp4", Title: "fixture", MIME: "video/mp4", Seekable: true}

func postWakeActions(t *testing.T, fixture *simkit.Player, want ...string) {
	t.Helper()
	if got := fixture.State().Actions; !slices.Equal(got, want) {
		t.Errorf("AVTransport actions %q, want %q", got, want)
	}
}

func TestPostWakeRendererAnswersButRefusesLoad(t *testing.T) {
	player, fixture, fetched := postWakePlayer(t, false)
	ctx := t.Context()
	fixture.Refuse(true)
	if !player.Answers(ctx) {
		t.Fatal("the fixture's transport read wasn't ready")
	}
	for range 2 {
		// This is a specific synthetic refusal, not a claim about the
		// actual LG's unknown first caster error. Even a persistent fault
		// may coexist with successful GetTransportInfo.
		// The driver reports the action and a bounded response excerpt;
		// the SOAP fault's numeric code may be beyond that excerpt.
		if err := player.Load(ctx, postWakeClip); err == nil || !strings.HasPrefix(err.Error(), "TV rejected SetAVTransportURI:") {
			t.Fatalf("expected explicit load refusal: %v", err)
		}
	}
	st := fixture.State()
	if st.URI != "" || st.State != "NO_MEDIA_PRESENT" || len(st.Fetches) != 0 {
		t.Fatalf("a refused load changed playback: %+v", st)
	}
	postWakeActions(t, fixture, "GetTransportInfo", "Stop", "SetAVTransportURI", "Stop", "SetAVTransportURI")
	fixture.Refuse(false) // explicit readiness barrier, then a new load
	if err := player.Load(ctx, postWakeClip); err != nil {
		t.Fatal(err)
	}
	if err := player.Play(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case url := <-fetched:
		if url != postWakeClip.URL {
			t.Fatalf("fetched %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the accepted fixture never fetched")
	}
	if got := player.State(ctx); got != "PLAYING" {
		t.Errorf("transport: %q", got)
	}
	postWakeActions(t, fixture, "GetTransportInfo", "Stop", "SetAVTransportURI", "Stop", "SetAVTransportURI", "Stop", "SetAVTransportURI", "Play", "GetTransportInfo")
}

func TestPostWakeRendererPlayFaultCanStillPlay(t *testing.T) {
	player, fixture, fetched := postWakePlayer(t, true)
	ctx := t.Context()
	if err := player.Load(ctx, postWakeClip); err != nil {
		t.Fatal(err)
	}
	if err := player.Play(ctx, time.Second); err == nil || !strings.Contains(err.Error(), "TV rejected Play:") {
		t.Fatalf("expected an HTTP/SOAP Play fault: %v", err)
	}
	select {
	case <-fetched:
	case <-time.After(5 * time.Second):
		t.Fatal("Play fault hid the fixture's accepted playback")
	}
	if got := player.State(ctx); got != "PLAYING" {
		t.Errorf("transport: %q", got)
	}
	postWakeActions(t, fixture, "Stop", "SetAVTransportURI", "Play", "GetTransportInfo")
}
