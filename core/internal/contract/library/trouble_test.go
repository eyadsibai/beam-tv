//go:build linux || darwin

package library

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
	l.write(l.h.Path("cache"), "a file")
	wantNoThumbs(t, l.rows(l.h, "recent"))
}

func TestTrouble_Errors(t *testing.T) {
	l := newLibraries(t)
	l.put()
	const signin = "refused Beam's sign-in (HTTP %d); set the library up again: beam library add ..."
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

// Reserve a TCP port on loopback without listening on it. Binding port zero
// directly avoids a gap between picking a free port and holding it. The socket
// deliberately doesn't set SO_REUSEADDR, so no other fixture can listen there.
func reservedClosedLibraryURL(t *testing.T) string {
	t.Helper()
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Close(fd); err != nil {
			t.Errorf("close the reserved library socket: %v", err)
		}
	})
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: 0, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	at, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return "http://127.0.0.1:" + strconv.Itoa(at.(*syscall.SockaddrInet4).Port)
}

// A library marked down should refuse a connection, while preventing a
// different fixture from listening on its port between two Beam commands.
func wantReservedRefusal(t *testing.T, address string) {
	t.Helper()
	addr := strings.TrimPrefix(address, "http://")
	if rival, err := net.Listen("tcp4", addr); err == nil {
		rival.Close()
		t.Fatal("the unavailable library's port could be reused")
	} else if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("trying to reuse the unavailable library's port: %v", err)
	}
	if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("the unavailable library accepted a connection")
	} else if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("connecting to the unavailable library: %v", err)
	}
}

func TestTrouble_OneLibraryDownStillListsTheOther(t *testing.T) {
	l := newLibraries(t)
	// Configure the unavailable library at a port already reserved for this
	// test, rather than leaving its original listener's port available.
	downURL := reservedClosedLibraryURL(t)
	l.px.close()
	l.px.URL = downURL
	l.put()
	down := "beam: px: can't reach " + l.px.URL + " (Connection refused)\n"
	wantEqual(t, "working library rows", rowIDs(t, l.rowsWithError(l.h, down, "recent")), []string{"jf:m1", "jf:e3"})
	wantReservedRefusal(t, l.px.URL)
	l.jf.items()
	l.beam(l.h, "recent", "--json").Want(1, "", down)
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
	l.beam(l.h, "recent").Want(1, "", "beam: px: no token for the library px; add it again: beam library add plex "+l.px.URL+"\n")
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
	l.write(l.configPath(), "BEAM_LIBRARY_kids_films='plex http://127.0.0.1:1'\n")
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
	l.beam(l.h, "remove", "jf").Want(0, "removed the library jf\n", "beam: couldn't sign Beam out of "+l.jf.URL+" (its token is for another address); its session stays until you end it there: Dashboard > Devices\n")
	if len(l.jf.paths()) != 0 {
		t.Error("session at another address reached this library")
	}
}

func TestGoOnly_ATokenOfAnyLetters(t *testing.T) {
	l := newLibraries(t)
	l.px = plexWithToken(t, "tök")
	l.beam(l.h.Input("tök\n"), "add", "plex", l.px.URL).WantMatch(1, "", regexp.QuoteMeta(plexAsks)+`.*refused Beam's sign-in.*\n`)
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
