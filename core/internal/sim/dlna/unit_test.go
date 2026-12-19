//go:build linux || darwin

package dlna

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

func TestInProcessControls(t *testing.T) {
	simtest.Turn(t)
	var captured []string
	s, err := Start(Options{AfterSOAP: func(action, body string) { captured = append(captured, action, body) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("movie")) }))
	t.Cleanup(media.Close)
	if st := s.State(); st.Name != defaultName || st.Power != "on" || st.Volume != 20 || st.Muted {
		t.Fatalf("initial state %+v", st)
	}
	if s.Port() != s.ControlPort() {
		t.Fatal("state is on a separate port")
	}
	do := func(action, body string) string {
		t.Helper()
		status, response := s.Do(action, body)
		if status != 200 {
			t.Fatalf("%s: %d %s", action, status, response)
		}
		return response
	}
	body := `<CurrentURI>` + media.URL + `/movie</CurrentURI><CurrentURIMetaData>&lt;res duration="0:00:30"&gt;movie&lt;/res&gt;</CurrentURIMetaData>`
	do("SetAVTransportURI", body)
	if !slices.Equal(captured, []string{"SetAVTransportURI", body}) {
		t.Fatalf("SOAP observer received %q", captured)
	}
	s.ClockStands(true)
	do("Play", "")
	do("Seek", "<Unit>REL_TIME</Unit><Target>0:00:09</Target>")
	time.Sleep(1100 * time.Millisecond)
	if s.State().Position != 9 || !strings.Contains(do("GetPositionInfo", ""), "<RelTime>0:00:09</RelTime>") {
		t.Fatalf("clock moved: %+v", s.State())
	}
	do("Pause", "")
	do("Play", "")
	before := s.State()
	if before.Position != 9 || len(before.Fetches) != 1 {
		t.Fatalf("resume restarted playback: %+v", before)
	}
	s.Ends(29)
	after := s.State()
	if after.Position != 29 || after.State != "STOPPED" || !slices.Equal(before.Actions, after.Actions) {
		t.Fatalf("self-stopped player: %+v", after)
	}
	s.ClockStands(false)
	if s.State().Position != 0 {
		t.Fatal("default stopped position did not return")
	}
	if err := s.Set(map[string]any{"power": "off", "refuse": "yes", "clear": 1}); err != nil {
		t.Fatal(err)
	}
	state := s.State()
	if state.Power != "off" || !state.Refuse || state.State != "NO_MEDIA_PRESENT" || len(state.Actions) != 0 || len(state.Fetches) != 0 {
		t.Fatalf("direct state change %+v", state)
	}
}

func TestExclusivePort(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if second, err := Start(Options{Host: s.Host()}); err == nil {
		second.Close()
		t.Fatal("another renderer shared the first's SSDP port")
	}
	s.Close()
	next, err := Start(Options{Host: s.Host()})
	if err != nil {
		t.Fatal("SSDP port remained bound:", err)
	}
	next.Close()
}
