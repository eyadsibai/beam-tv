package dlna

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A TV's reply that redirects isn't followed, for SOAP's POST as for the description's
// GET: the request never leaves the TV, and the 3xx is the error.
func TestFetchNeverFollowsARedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		io.WriteString(w, "<CurrentVolume>9</CurrentVolume>")
	}))
	defer other.Close()
	for _, code := range []int{301, 302, 303, 307, 308} {
		tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", other.URL+"/x")
			w.WriteHeader(code)
			io.WriteString(w, "moved")
		}))
		for _, method := range []string{"GET", "POST"} {
			_, err := fetch(context.Background(), method, tv.URL+"/ctl", []byte("<x/>"), nil, 5*time.Second, replyLimit)
			var he *httpError
			if !errors.As(err, &he) || he.code != code || string(he.body) != "moved" {
				t.Errorf("%s answered %d: got %v, want the %d as an httpError with its body", method, code, err, code)
			}
		}
		tv.Close()
	}
	// a Location that doesn't parse is the same 3xx, not a failure to answer
	for _, loc := range []string{"http://a b/x", "%zz"} {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(302)
			io.WriteString(w, "moved")
		}))
		if _, err := soap(context.Background(), bad.URL, "urn:x", "GetVolume", nil, 5*time.Second); err == nil ||
			err.Error() != "TV rejected GetVolume: moved" {
			t.Errorf("Location %q: %v", loc, err)
		}
		bad.Close()
	}
	if n := elsewhere.Load(); n != 0 {
		t.Errorf("a redirect was followed %d times", n)
	}
	// and soap reports it as the TV rejecting the action
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", other.URL+"/x")
		w.WriteHeader(302)
		io.WriteString(w, "moved")
	}))
	defer tv.Close()
	if _, err := soap(context.Background(), tv.URL, "urn:x", "GetVolume", nil, 5*time.Second); err == nil ||
		err.Error() != "TV rejected GetVolume: moved" {
		t.Errorf("soap after a redirect: %v", err)
	}
}

// endless is a reply body that never ends.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// A reply that never ends is read up to replyLimit and no further, for a 2xx and an error.
func TestFetchCapsTheReply(t *testing.T) {
	for _, code := range []int{200, 500} {
		tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			io.Copy(w, endless{}) // ends when the client hangs up
		}))
		data, err := fetch(context.Background(), "POST", tv.URL, []byte("<x/>"), nil, 5*time.Second, replyLimit)
		var he *httpError
		if errors.As(err, &he) {
			data, err = he.body, nil
		}
		if err != nil || len(data) != replyLimit || strings.Trim(string(data), "x") != "" {
			t.Errorf("%d: got %d bytes, %v; want %d", code, len(data), err, replyLimit)
		}
		tv.CloseClientConnections()
		tv.Close()
	}
	// soap reads the same: a volume past the limit isn't seen
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat(" ", replyLimit)+"<CurrentVolume>9</CurrentVolume>")
	}))
	defer tv.Close()
	out, err := soap(context.Background(), tv.URL, "urn:x", "GetVolume", nil, 5*time.Second)
	if err != nil || len(out) != replyLimit || strings.Contains(out, "CurrentVolume") {
		t.Errorf("soap read %d bytes (%v); want %d without the volume", len(out), err, replyLimit)
	}
}
