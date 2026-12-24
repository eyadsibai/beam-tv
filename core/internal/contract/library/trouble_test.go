//go:build linux || darwin

package library

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func wantNoThumbs(t *testing.T, rows []object) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatal("no rows to check")
	}
	for _, row := range rows {
		if row["thumb"] != "" {
			t.Errorf("%v has an unexpected thumbnail: %v", row["id"], row["thumb"])
		}
	}
}

func TestThumbnails_OneAlreadyHereIsntFetchedAgain(t *testing.T) {
	l := newLibraries(t)
	l.put()
	first := l.rows(l.h, "recent")
	l.jf.clearRequests()
	l.px.clearRequests()
	wantEqual(t, "cached rows", l.rows(l.h, "recent"), first)
	for _, path := range append(l.jf.paths(), l.px.paths()...) {
		if strings.Contains(path, "Images") || strings.Contains(path, "photo") {
			t.Errorf("cached thumbnail fetched again (%s)", path)
		}
	}
}

func TestThumbnails_ARowWithoutOne(t *testing.T) {
	l := newLibraries(t)
	l.put()
	for _, how := range []reply{{status: 404}, {body: []byte{}}, {cut: true}} {
		l.jf.say("/Items/m1/Images/Primary", how)
		l.px.say("/photo/:/transcode", how)
		wantNoThumbs(t, l.rows(l.h, "recent"))
	}
	thumbs, err := os.ReadDir(l.h.Path("cache/beam/thumbs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(thumbs) != 0 {
		t.Errorf("saved incomplete thumbnails: %v", thumbs)
	}
}

func TestThumbnails_TheCacheCantBeWritten(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	if err := os.RemoveAll(l.h.Path("cache")); err != nil {
		t.Fatal(err)
	}
	l.write(l.h.Path("cache"), "a file")
	wantNoThumbs(t, l.rows(l.h, "recent"))
}

func TestTrouble_Errors(t *testing.T) {
	l := newLibraries(t)
	l.put()
	const signin = "refused Rimokon's sign-in (HTTP %d); set the library up again: rimokon library add ..."
	for _, c := range []struct {
		how  reply
		says string
	}{
		{reply{status: 401}, fmt.Sprintf(signin, 401)},
		{reply{status: 403}, fmt.Sprintf(signin, 403)},
		{reply{status: 404}, "has nothing at that address (HTTP 404); is the address right, and is it that kind of server?"},
		{reply{status: 500}, "answered HTTP 500"},
		{reply{body: []byte("<html>hi</html>")}, "didn't answer like a media server (no JSON); is the address right?"},
		{reply{cut: true}, "sent a broken reply (IncompleteRead)"},
	} {
		for _, target := range []struct {
			s          *server
			path, name string
		}{{l.jf, "/Items", "jf"}, {l.px, "/library/sections", "px"}} {
			target.s.clearReplies()
			target.s.say(target.path, c.how)
			l.beam(l.h, "recent", "--library", target.name).Want(1, "", fmt.Sprintf("beam: %s: %s %s\n", target.name, target.s.URL, c.says))
		}
	}
	if !regexp.MustCompile(`(?m) beam ERROR \[\d+\] library recent: exit 1 in `).MatchString(l.log()) {
		t.Error("missing failure log line")
	}
}

func TestTrouble_NothingAtAllIsNothingFound(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.jf.say("/Items", reply{body: []byte(" \n")})
	l.beam(l.h, "recent").Want(0, "nothing found\n", "")
	l.beam(l.h, "recent", "--json").Want(0, "[]\n", "")
}

// Loopback already checked that the port was free. Leave it unbound for
// every probe and Beam request, instead of opening another short-lived
// listener before each dial.
func wantUnboundRefusal(t *testing.T, address string) {
	t.Helper()
	addr := strings.TrimPrefix(address, "http://")
	if err := checkUnavailableRefusal(addr, net.DialTimeout); err != nil {
		t.Fatal(err)
	}
}

func checkUnavailableRefusal(addr string, dial func(string, string, time.Duration) (net.Conn, error)) error {
	// Darwin can transiently reset a connect to this recently checked port.
	// Retry only that error, and still require a definitive refusal.
	for attempt := 1; ; attempt++ {
		conn, err := dial("tcp4", addr, time.Second)
		if err == nil {
			conn.Close()
			return errors.New("the unavailable library accepted a connection")
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil
		}
		if !errors.Is(err, syscall.ECONNRESET) || attempt == 3 {
			return fmt.Errorf("connecting to the unavailable library: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnavailableLibraryRequiresConnectionRefusal(t *testing.T) {
	for _, c := range []struct {
		name  string
		errs  []error
		calls int
		want  error
	}{
		{"refusal", []error{syscall.ECONNREFUSED}, 1, nil},
		{"reset then refusal", []error{syscall.ECONNRESET, syscall.ECONNREFUSED}, 2, nil},
		{"two resets then refusal", []error{syscall.ECONNRESET, syscall.ECONNRESET, syscall.ECONNREFUSED}, 3, nil},
		{"persistent reset", []error{syscall.ECONNRESET, syscall.ECONNRESET, syscall.ECONNRESET}, 3, syscall.ECONNRESET},
		{"timeout", []error{os.ErrDeadlineExceeded, syscall.ECONNREFUSED}, 1, os.ErrDeadlineExceeded},
		{"reset then timeout", []error{syscall.ECONNRESET, os.ErrDeadlineExceeded, syscall.ECONNREFUSED}, 2, os.ErrDeadlineExceeded},
		{"other error", []error{syscall.EADDRNOTAVAIL, syscall.ECONNREFUSED}, 1, syscall.EADDRNOTAVAIL},
	} {
		t.Run(c.name, func(t *testing.T) {
			const addr = "127.0.0.1:18771"
			calls := 0
			err := checkUnavailableRefusal(addr, func(network, address string, timeout time.Duration) (net.Conn, error) {
				if network != "tcp4" || address != addr || timeout != time.Second || calls >= len(c.errs) {
					t.Fatalf("unexpected dial %d: %s %s %v", calls, network, address, timeout)
				}
				result := c.errs[calls]
				calls++
				return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", result)}
			})
			if !errors.Is(err, c.want) || calls != c.calls {
				t.Errorf("after %d dials: got %v, want %v after %d dials", calls, err, c.want, c.calls)
			}
		})
	}
	for _, resets := range []int{0, 1} {
		t.Run(fmt.Sprintf("accepted after %d resets", resets), func(t *testing.T) {
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			// Even a broken helper must not leave the final assertion blocked.
			if err := peer.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			calls := 0
			err := checkUnavailableRefusal("127.0.0.1:18771", func(string, string, time.Duration) (net.Conn, error) {
				calls++
				if calls <= resets {
					return nil, syscall.ECONNRESET
				}
				if calls > resets+1 {
					t.Fatal("retried an accepted connection")
				}
				return conn, nil
			})
			if err == nil || err.Error() != "the unavailable library accepted a connection" {
				t.Fatalf("accepted connection reported %v", err)
			}
			if _, err := peer.Write([]byte{1}); !errors.Is(err, io.ErrClosedPipe) {
				t.Errorf("accepted connection was left open: %v", err)
			}
		})
	}
	t.Run("real listener", func(t *testing.T) {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := checkUnavailableRefusal(listener.Addr().String(), net.DialTimeout); err == nil || err.Error() != "the unavailable library accepted a connection" {
			t.Fatalf("live loopback listener reported %v", err)
		}
	})
}

func TestTrouble_OneLibraryDownStillListsTheOther(t *testing.T) {
	l := newLibraries(t)
	// Use a dedicated port below the normal ephemeral ranges. Loopback
	// checks availability and holds the fixed-port fixture turn on macOS
	// (and forced one-loopback Linux); no socket is bound during the test's
	// requests. A bound, unlistening socket can time out on Darwin rather
	// than refuse a connection. Other random-port fixtures won't select this
	// port in the normal ephemeral ranges.
	const downPort = 18771
	host := contract.Loopback(t, downPort)
	l.px.close()
	l.px.URL = "http://" + net.JoinHostPort(host, strconv.Itoa(downPort))
	noProxy := "127.0.0.1," + host
	l.h = l.h.With("no_proxy="+noProxy, "NO_PROXY="+noProxy)
	l.put()
	down := "beam: px: can't reach " + l.px.URL + " (Connection refused)\n"
	wantUnboundRefusal(t, l.px.URL)
	wantEqual(t, "working library rows", rowIDs(t, l.rowsWithError(l.h, down, "recent")), []string{"jf:m1", "jf:e3"})
	wantUnboundRefusal(t, l.px.URL)
	l.jf.items()
	l.beam(l.h, "recent", "--json").Want(1, "", down)
	wantUnboundRefusal(t, l.px.URL)
}

func TestTrouble_AServerThatDoesntAnswer(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.jf.say("/Items", reply{hold: true})
	start := time.Now()
	l.beam(l.h, "recent").Want(1, "", "beam: jf: "+l.jf.URL+" didn't answer within 10s\n")
	if took := time.Since(start); took >= 20*time.Second {
		t.Errorf("server timeout took %v", took)
	}
}

func wantNoCredential(t *testing.T, a asked, header string) {
	t.Helper()
	if _, ok := a.Header[http.CanonicalHeaderKey(header)]; ok {
		t.Errorf("redirect carried a %s header", header)
	}
	if strings.Contains(a.Address+fmt.Sprint(a.Header), token) {
		t.Error("redirect carried the saved token")
	}
}

func TestTrouble_ARedirectKeepsTheTokenToItsOwnServer(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	other := jellyfin(t)
	l.jf.say("/Items", reply{redirect: other.URL + "/Items"})
	l.beam(l.h, "recent").Want(1, "", "beam: jf: "+refusedSignIn(l.jf.URL, 401))
	reqs := other.requests()
	if len(reqs) != 1 {
		t.Fatalf("redirected server got %d requests, want 1", len(reqs))
	}
	wantNoCredential(t, reqs[0], "Authorization")
	l.jf.say("/Items", reply{redirect: "/Items/m1/Images/Primary"})
	l.jf.say("/Items/m1/Images/Primary", reply{body: object{"Items": []object{episode("e1", 1)}}})
	l.wantIDs([]string{"jf:e1"}, "recent")
}

func TestTrouble_ARedirectKeepsPlexsTokenToo(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	other := plex(t)
	port := l.px.URL[strings.LastIndex(l.px.URL, ":")+1:]
	for _, c := range []struct {
		to     string
		server *server
	}{{other.URL, other}, {"http://localhost:" + port, l.px}} {
		l.px.clearRequests()
		l.px.say("/library/sections", reply{redirect: c.to + "/elsewhere"})
		l.beam(l.h, "recent").Want(1, "", "beam: px: "+refusedSignIn(l.px.URL, 401))
		var reqs []asked
		for _, a := range c.server.requests() {
			if a.Path == "/elsewhere" {
				reqs = append(reqs, a)
			}
		}
		if len(reqs) != 1 {
			t.Fatalf("redirected server got %d redirected requests, want 1", len(reqs))
		}
		wantNoCredential(t, reqs[0], "X-Plex-Token")
	}
}

func TestTrouble_ASearchThatFailsIsntInTheLog(t *testing.T) {
	l := newLibraries(t)
	l.put()
	for _, target := range []struct {
		s          *server
		path, name string
	}{{l.jf, "/Items", "jf"}, {l.px, "/hubs/search", "px"}} {
		for _, how := range []reply{{status: 500}, {status: 404}, {body: []byte("zanzibar")}, {cut: true}} {
			target.s.say(target.path, how)
			l.beam(l.h, "search", "zanzibar", "--library", target.name).WantMatch(1, "", regexp.QuoteMeta("beam: "+target.name+": "+target.s.URL+" ")+`.*\n`)
		}
	}
	log := l.log()
	if !strings.Contains(log, "library search: exit 1 in ") || strings.Contains(log, "zanzibar") {
		t.Error("the failed search wasn't logged privately")
	}
}

func TestTrouble_AnotherServersTokenIsNeverSent(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	l.token("px", object{"url": l.jf.URL, "token": token})
	l.beam(l.h, "recent").Want(1, "", "beam: px: no token for the library px; add it again: rimokon library add plex "+l.px.URL+"\n")
	if len(l.px.paths()) != 0 {
		t.Error("token for another address reached Plex")
	}
}

func TestGoOnly_ACurrentTVThatsGoneIsNoMatter(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	listed := "  px             plex      " + l.px.URL + "\n"
	l.beam(l.h.With("BEAM_TV=nope"), "list").Want(0, listed, "")
	l.call(l.h, "-s", "nope", "library", "list").Want(0, listed, "")
}

func TestGoOnly_TheLogSaysWhyWithoutALibrarysName(t *testing.T) {
	l := newLibraries(t)
	l.write(l.configPath(), "[library.kids_films]\nkind = 'plex'\nurl = 'http://127.0.0.1:1'\n")
	l.beam(l.h, "recent").WantMatch(1, "", `.*no token for the library kids_films.*\n`)
	l.beam(l.h, "recent", "--library", "x").Want(1, "", "beam: no library called 'x' (known: kids_films)\n")
	l.putOnly("px")
	l.px.say("/library/sections", reply{status: 500})
	l.beam(l.h, "recent").Want(1, "", "beam: px: "+l.px.URL+" answered HTTP 500\n")
	var why []string
	for _, match := range regexp.MustCompile(`library recent: exit 1 in [0-9.]+s: (.*)`).FindAllStringSubmatch(l.log(), -1) {
		why = append(why, match[1])
	}
	wantEqual(t, "log reasons", why, []string{"no token for the library", "no such library", "the link answered HTTP 500"})
	if strings.Contains(l.log(), "kids_films") {
		t.Error("the library's name is in the log")
	}
}

func TestGoOnly_RemoveSaysWhenASessionStays(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	l.token("jf", object{"url": "http://127.0.0.2:8096", "token": token, "session": true})
	l.beam(l.h, "remove", "jf").Want(0, "removed the library jf\n", "beam: couldn't sign Rimokon out of "+l.jf.URL+" (its token is for another address); its session, called Beam there, stays until you end it there: Dashboard > Devices\n")
	if len(l.jf.paths()) != 0 {
		t.Error("session at another address reached this library")
	}
}

func TestGoOnly_ATokenOfAnyLetters(t *testing.T) {
	l := newLibraries(t)
	l.px = plexWithToken(t, "tök")
	l.beam(l.h.Input("tök\n"), "add", "plex", l.px.URL).WantMatch(1, "", regexp.QuoteMeta(plexAsks)+`.*refused Rimokon's sign-in.*\n`)
}

func TestGoOnly_PicturesThatDontComeHoldTheRowsUp15SAtMost(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	var movies []object
	for i := range 20 {
		id := "m" + strconv.Itoa(i)
		movies = append(movies, movie(id))
		l.jf.say("/Items/"+id+"/Images/Primary", reply{hold: true})
	}
	l.jf.items(movies...)
	start := time.Now()
	rows := l.rows(l.h, "recent")
	wantEqual(t, "listed rows", len(rows), len(movies))
	wantNoThumbs(t, rows)
	if took := time.Since(start); took >= 19*time.Second {
		t.Errorf("pictures held the rows for %v", took)
	}
}
