package roku

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestTypeStopsOnReplacementBetweenCharacters(t *testing.T) {
	var replaced atomic.Bool
	var wrong atomic.Int32
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			mac := "aa:bb:cc:dd:ee:ff"
			if replaced.Load() {
				mac = "aa:bb:cc:dd:ee:fe"
			}
			io.WriteString(w, identifiedTVInfo(mac))
			return
		}
		if replaced.Swap(true) {
			wrong.Add(1)
		}
	}, nil)
	s, err := d.Connect(t.Context(), device.PairNever)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.(*session).Type(t.Context(), "abc", true)
	if !replaced.Load() || !errors.Is(err, device.ErrCantDo) || wrong.Load() != 0 {
		t.Fatalf("replacement received %d actions, err=%v", wrong.Load(), err)
	}
}

func TestUnidentifiedSessionCannotAcceptReplacement(t *testing.T) {
	var replaced atomic.Bool
	var wrong atomic.Int32
	d := testDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/query/device-info" {
			info := tvInfo
			if replaced.Load() {
				info = identifiedTVInfo("aa:bb:cc:dd:ee:fe")
			}
			io.WriteString(w, info)
			return
		}
		if r.URL.Path == "/query/active-app" {
			io.WriteString(w, `<active-app><app>Roku</app></active-app>`)
			return
		}
		wrong.Add(1)
	}, nil)
	s, err := d.Connect(t.Context(), device.PairNever)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if status, err := s.Status(t.Context()); err != nil || status.Power != "on" || status.App != "home" {
		t.Fatalf("read-only status: %+v, err=%v", status, err)
	}
	replaced.Store(true)
	err = s.Key(t.Context(), "home")
	if !errors.Is(err, device.ErrCantDo) || wrong.Load() != 0 {
		t.Fatalf("unknown original identity allowed replacement; actions=%d err=%v", wrong.Load(), err)
	}
}
