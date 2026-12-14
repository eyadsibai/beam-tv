package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/library"
)

// mediaServer is a server of a kind on loopback, set up as the library called name.
func mediaServer(t *testing.T, name, kind string, answer http.HandlerFunc) (url string) {
	t.Helper()
	srv := httptest.NewServer(answer)
	t.Cleanup(srv.Close)
	l := library.Library{Name: name, Kind: kind, URL: srv.URL}
	if err := l.SaveToken("tok-3f9a1c0d5e7b4a2f", false); err != nil {
		t.Fatal(err)
	}
	if _, err := config.SaveLibrary(name, l.Setting()); err != nil {
		t.Fatal(err)
	}
	return srv.URL
}

// libraryBox is an empty home, without the proxies and the cache of whoever runs the tests.
func libraryBox(t *testing.T) {
	t.Helper()
	sandbox(t, "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
}

// A server that answers with something else doesn't hide what the others have.
func TestLibraryOneServerThatIsntOne(t *testing.T) {
	libraryBox(t)
	odd := mediaServer(t, "a", "plex", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `["x"]`) })
	mediaServer(t, "b", "jellyfin", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Items": [{"Id": "m1", "Name": "Two  \u001b[2Jspaces", "ProductionYear": 2016}]}`)
	})
	said := "beam: a: " + odd + " didn't answer like a media server (it sent something else); is the address right?\n"
	for _, args := range [][]string{{"library", "recent"}, {"library", "search", "x"}} {
		code, out, errs, _, _ := runBeam(t, args...)
		if want := fmt.Sprintf("%-24s %s\n", "b:m1", "Two [2Jspaces (2016)"); code != 0 || out != want || errs != said {
			t.Errorf("%v: exit %d, %q %q", args, code, out, errs)
		}
	}
	if code, out, errs, _, _ := runBeam(t, "library", "recent", "--library", "a"); code != 1 || out != "" || errs != said {
		t.Errorf("exit %d, %q %q", code, out, errs)
	}
}

// Ctrl-C while a server is asked: nothing more is said, the next one isn't asked, and beam ends by it.
func TestLibraryStopsAtASignal(t *testing.T) {
	takeSignals(t)
	libraryBox(t)
	mediaServer(t, "a", "plex", func(w http.ResponseWriter, r *http.Request) {
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-r.Context().Done()
	})
	mediaServer(t, "b", "plex", func(w http.ResponseWriter, r *http.Request) { t.Error("asked") })
	start := time.Now()
	code, out, errs, b, _ := runBeam(t, "library", "recent")
	if code != 130 || b.endBy != syscall.SIGINT || out+errs != "" || time.Since(start) > 5*time.Second {
		t.Errorf("exit %d by %v after %v: %q %q", code, b.endBy, time.Since(start), out, errs)
	}
}

// A signal while the server checks the token: nothing is set up.
func TestLibraryAddStopsAtASignal(t *testing.T) {
	takeSignals(t)
	libraryBox(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-r.Context().Done()
	}))
	defer srv.Close()
	stdinFrom(t, "tok-3f9a1c0d5e7b4a2f\n")
	code, out, errs, b, _ := runBeam(t, "library", "add", "plex", srv.URL)
	if code != 143 || b.endBy != syscall.SIGTERM || out != "" || strings.Contains(errs, "beam:") || configNow(t) != "" {
		t.Errorf("exit %d by %v: %q %q, config %q", code, b.endBy, out, errs, configNow(t))
	}
	if _, err := os.Stat(library.TokenFile("plex")); err == nil {
		t.Error("the token was saved")
	}
}
