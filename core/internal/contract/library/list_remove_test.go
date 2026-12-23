//go:build linux || darwin

package library

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestListAndRemove_List(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h, "list").Want(0, "no library set up; add one: rimokon library add jellyfin|plex URL\n", "")
	l.beam(l.h, "list", "--json").Want(0, "[]\n", "")
	l.put()
	l.token("px", object{"url": "http://127.0.0.2:32400", "token": "x"})
	l.beam(l.h, "list").Want(0, "  jf             jellyfin  "+l.jf.URL+"\n  px             plex      "+l.px.URL+"  (no token: add it again)\n", "")
	l.beam(l.h, "list", "--json").Want(0, fmt.Sprintf(`[{"name": "jf", "kind": "jellyfin", "url": %q, "signed_in": true}, {"name": "px", "kind": "plex", "url": %q, "signed_in": false}]`+"\n", l.jf.URL, l.px.URL), "")
	l.beam(l.h, "list", "all").Want(1, "", "beam: usage: rimokon library list [--json]\n")
	if len(l.jf.paths())+len(l.px.paths()) != 0 {
		t.Error("list reached a server")
	}
}

func TestListAndRemove_WhichLinesAreLibraries(t *testing.T) {
	l := newLibraries(t)
	l.write(l.configPath(), `[library.a]
kind = "plex"
url = "http://127.0.0.2:1/"
server = "s"
user = "u"
extra.other = "1"
[library.b]
kind = "emby"
url = "http://127.0.0.2"
[library.c]
kind = "plex"
[library.e]
kind = "jellyfin"
url = "http://127.0.0.3/path/"
`)
	l.write(l.learnedPath(), "BEAM_LIBRARY_f='plex http://127.0.0.4'\nBEAM_LIBRARY_a='plex http://127.0.0.5'\n")
	var got []string
	for _, row := range l.rows(l.h, "list") {
		got = append(got, fmt.Sprint(row["name"], " ", row["kind"], " ", row["url"]))
	}
	slices.Sort(got)
	wantEqual(t, "valid libraries", got, []string{"a plex http://127.0.0.2:1", "e jellyfin http://127.0.0.3/path", "f plex http://127.0.0.4"})
	// Native TOML rejects invalid names rather than silently ignoring them.
	for _, name := range []string{"D", ""} {
		l.write(l.configPath(), fmt.Sprintf("[library.%s]\nkind = 'plex'\nurl = 'http://127.0.0.2'\n", contract.TOMLKey(name)))
		l.beam(l.h, "list").WantMatch(2, "", `beam: .*:1: invalid or unknown TOML setting .+\n`)
	}

}

func TestListAndRemove_ATokenFileThatIsntOne(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	for _, text := range []string{"", "{", "[]", `"x"`, fmt.Sprintf(`{"url":%q}`, l.px.URL), `{"token": "t"}`} {
		l.write(l.keys("px.token"), text)
		l.beam(l.h, "list").WantMatch(0, `.*\(no token: add it again\)\n`, "")
	}
	l.beam(l.h, "recent").Want(1, "", "beam: px: no token for the library px; add it again: rimokon library add plex "+l.px.URL+"\n")
	if len(l.px.paths()) != 0 {
		t.Error("invalid token file reached Plex")
	}
}

func TestListAndRemove_RemoveEndsBeamsOwnSession(t *testing.T) {
	l := newLibraries(t)
	l.add("jf", "px")
	l.jf.clearRequests()
	l.beam(l.h, "remove", "jf").Want(0, "removed the library jf\n", "")
	reqs := l.jf.requests()
	if len(reqs) != 1 {
		t.Fatalf("removal sent %d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != "POST" || r.Address != "/Sessions/Logout" || len(r.Body) != 0 || !strings.Contains(r.Header.Get("Authorization"), `Token="`+token+`"`) {
		t.Error("wrong logout request")
	}
	absent(t, l.keys("jf.token"))
	wantEqual(t, "remaining config", l.config(), libraryTOML("px", "plex", l.px.URL, "", "px-1"))
	l.px.clearRequests()
	l.beam(l.h, "forget", "p").Want(0, "removed the library px\n", "")
	if len(l.px.paths()) != 0 {
		t.Error("Rimokon tried to revoke the user's pasted Plex token")
	}
	wantEqual(t, "empty config", strings.TrimSpace(l.config()), "")
}

func TestListAndRemove_RemoveLeavesAnAPIKeyAlone(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h.Input(paste), "add", "jellyfin", l.jf.URL, "--api-key").Want(0, added("Home", "jellyfin", l.configPath()), keyAsks)
	l.jf.clearRequests()
	l.beam(l.h, "remove", "jellyfin").Want(0, "removed the library jellyfin\n", "")
	if len(l.jf.paths()) != 0 {
		t.Error("Rimokon tried to revoke the user's API key")
	}
}

func TestListAndRemove_RemoveWhenTheServerDoesntSignOut(t *testing.T) {
	l := newLibraries(t)
	l.add("jf")
	l.jf.say("/Sessions/Logout", reply{status: 500})
	l.beam(l.h, "remove", "jf").Want(0, "removed the library jf\n", fmt.Sprintf("beam: couldn't sign Rimokon out of %s (%s answered HTTP 500); its session, called Beam there, stays until you end it there: Dashboard > Devices\n", l.jf.URL, l.jf.URL))
	absent(t, l.keys("jf.token"))
}

func TestListAndRemove_RemoveKeepsALibraryWhoseTokenCantGo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove a file from a read-only folder")
	}
	l := newLibraries(t)
	l.putOnly("px")
	if err := os.Chmod(l.keys(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(l.keys(), 0o700); err != nil {
			t.Error(err)
		}
	})
	l.beam(l.h, "remove", "px").Want(1, "", "beam: couldn't remove its token ("+l.keys("px.token")+"): Permission denied\n")
	if err := os.Chmod(l.keys(), 0o700); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.config(), "[library.px]") {
		t.Error("failed token removal changed config")
	}
	l.beam(l.h, "remove", "px").Want(0, "removed the library px\n", "")
}

func TestListAndRemove_RemoveTakesOneSavedWhileTheConfigWasReadOnly(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	l.write(l.learnedPath(), "BEAM_LIBRARY_px='plex "+l.px.URL+" server=px-1'\n")
	l.beam(l.h, "remove", "px").Want(0, "removed the library px\n", "")
	wantEqual(t, "config", strings.TrimSpace(l.config()), "")
	wantEqual(t, "learned", strings.TrimSpace(l.read(l.learnedPath())), "")
	l.beam(l.h, "remove", "px").Want(1, "", noneSetUp)
}

func TestListAndRemove_RemoveWhatsRefused(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h, "remove", "x").Want(1, "", noneSetUp)
	l.put()
	before := l.config()
	const usage = "beam: usage: rimokon library remove NAME\n"
	l.beam(l.h, "remove").Want(1, "", usage)
	l.beam(l.h, "remove", "jf", "px").Want(1, "", usage)
	l.beam(l.h, "remove", "tv").Want(1, "", "beam: no library called 'tv' (known: jf, px)\n")
	wantEqual(t, "retained config", l.config(), before)
}

func TestListAndRemove_ATVsNameIsNotALibrarys(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	l.write(l.configPath(), l.config()+"[tv.px]\nkind = 'dlna'\nhost = '127.0.0.7'\n")
	if r := l.call(l.h, "forget", "px"); r.Code != 0 {
		t.Errorf("forget TV failed: %q", r.Err)
	}
	_, credential := l.saved("px")
	if credential != token {
		t.Error("forgetting a TV changed the library token")
	}
	if strings.Contains(l.config(), "[tv.px]") {
		t.Error("forgotten TV line is still in config")
	}
}

func TestTheConfigsOwnSettings_AProxy(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	// Go's HTTP transport bypasses proxies for canonical loopback IPs. The seal
	// recognizes 127.1 as the equivalent loopback address, while netip.ParseAddr
	// (used by ProxyFromEnvironment) does not. This keeps the proxy case on loopback
	// and exercises proxy forwarding on both Linux and Darwin.
	const away = "http://127.1:8096"
	l.token("jf", object{"url": away, "token": token})
	l.write(l.configPath(), strings.ReplaceAll(l.config(), l.jf.URL, away)+"[environment]\nHTTP_PROXY = '"+l.jf.URL+"'\nNO_PROXY = ''\n")
	if got := l.rows(l.h, "recent"); len(got) != 2 {
		t.Errorf("proxy returned %d rows, want 2", len(got))
	}
	requests := l.jf.requests()
	if len(requests) == 0 || !strings.HasPrefix(requests[0].Address, away+"/Items?") {
		t.Error("the configured HTTP proxy wasn't used")
	}
}

func TestTheConfigsOwnSettings_OneThatCantBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	l := newLibraries(t)
	l.putOnly("px")
	if err := os.Chmod(l.configPath(), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(l.configPath(), 0o600); err != nil {
			t.Error(err)
		}
	})
	for _, args := range [][]string{{"list"}, {"recent"}, {"search", "x"}, {"remove", "px"}} {
		l.beam(l.h, args...).Want(1, "", "beam: can't read "+l.configPath()+": permission denied\n")
	}
	if err := os.Chmod(l.configPath(), 0o600); err != nil {
		t.Fatal(err)
	}
	_, credential := l.saved("px")
	if credential != token {
		t.Error("unreadable config changed the library token")
	}
}

func TestWords_Help(t *testing.T) {
	l := newLibraries(t)
	r := l.beam(l.h, "--help")
	r.WantMatch(0, regexp.QuoteMeta("  rimokon library add jellyfin URL [--name NAME] [--user USER] [--api-key]\n")+`(?s:.*)`, "")
	for _, args := range [][]string{nil, {"-h"}, {"help"}} {
		l.beam(l.h, args...).Want(0, r.Out, "")
	}
	for _, part := range []string{"add plex URL [--name NAME]", "list [--json]", "remove NAME", "search [--json] [--library NAME] [--limit N] [--] QUERY | --stdin", "recent [--json] [--library NAME] [--limit N]"} {
		if !strings.Contains(r.Out, "  rimokon library "+part) {
			t.Errorf("help omits %s", part)
		}
	}
}

func TestWords_AnUnknownCommand(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h, "zanzibar").Want(1, "", "beam: unknown command 'zanzibar' (rimokon library --help)\n")
}

// A removal that fails leaves the library set up, so its password session must stay too: the
// token is still saved, and signed out it would fail on the next play. Both ways ForgetHeld can
// fail: the token can't go, and the settings can't be saved (the token is then put back).
func TestListAndRemove_AFailedRemoveDoesntSignOut(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove a file from a read-only folder")
	}
	l := newLibraries(t)
	l.add("jf")
	l.jf.clearRequests()
	if err := os.Chmod(l.keys(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(l.keys(), 0o700) })
	l.beam(l.h, "remove", "jf").Want(1, "", "beam: couldn't remove its token ("+l.keys("jf.token")+"): Permission denied\n")
	if err := os.Chmod(l.keys(), 0o700); err != nil {
		t.Fatal(err)
	}
	if paths := l.jf.paths(); len(paths) != 0 {
		t.Errorf("a removal whose token couldn't go asked the server for %v", paths)
	}

	lock := l.h.Path("state/beam/settings.lock")
	if err := os.Remove(lock); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	r := l.beam(l.h, "remove", "jf")
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "couldn't remove the library") {
		t.Fatalf("remove with the settings unsaveable: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if paths := l.jf.paths(); len(paths) != 0 {
		t.Errorf("a removal whose settings couldn't be saved asked the server for %v", paths)
	}
	if _, err := os.Stat(l.keys("jf.token")); err != nil {
		t.Errorf("the token wasn't put back: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	l.beam(l.h, "remove", "jf").Want(0, "removed the library jf\n", "")
	if paths := l.jf.paths(); len(paths) != 1 || paths[0] != "/Sessions/Logout" {
		t.Errorf("the removal that worked asked for %v, want the sign-out alone", paths)
	}
}
