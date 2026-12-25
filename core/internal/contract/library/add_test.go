//go:build linux || darwin

package library

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	noneSetUp   = "beam: no library set up; add one: rimokon library add jellyfin|plex URL\n"
	addUsage    = "beam: usage: rimokon library add jellyfin|plex URL [--name NAME] [--user USER] [--api-key]\n"
	searchUsage = "beam: usage: rimokon library search [--json] [--library NAME] [--] QUERY | --stdin\n"
	plexAsks    = "Plex token (Plex Web: a video's ... menu, Get Info, View XML; the X-Plex-Token= part of the address).\n"
	keyAsks     = "A Jellyfin API key (Dashboard, API Keys, +).\n"
	signIn      = user + "\n" + password + "\n"
	paste       = token + "\n"
)

func refusedSignIn(address string, code int) string {
	return fmt.Sprintf("%s refused Rimokon's sign-in (HTTP %d); set the library up again: rimokon library add ...\n", address, code)
}

func added(name, library, path string) string {
	return fmt.Sprintf("added %s as the library %s (saved in %s); try: rimokon library recent\n", name, library, path)
}

// add signs into the named test libraries, just as the previous suite's setup did.
func (l *libraries) add(names ...string) {
	l.t.Helper()
	for _, name := range names {
		switch name {
		case "jf":
			l.beam(l.h.Input(signIn), "add", "jellyfin", l.jf.URL, "--name", "jf").Want(0, added("Home", "jf", l.configPath()), "")
		case "px":
			l.beam(l.h.Input(paste), "add", "plex", l.px.URL, "--name", "px").Want(0, added("Plexy", "px", l.configPath()), plexAsks)
		default:
			l.t.Fatalf("unknown fixture library %s", name)
		}
	}
}

func TestAdd_APasswordIsSentAsTyped(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h.Input("  "+user+"  \n  "+password+" \r\n"), "add", "jellyfin", l.jf.URL).Want(1, "", "beam: "+refusedSignIn(l.jf.URL, 401))
	r := l.jf.requests()
	if len(r) != 1 {
		t.Fatalf("sign-in made %d requests, want 1", len(r))
	}
	if got := decodeObject(t, string(r[0].Body)); len(got) != 2 || got["Username"] != user || got["Pw"] != "  "+password+" " {
		t.Error("the password did not keep its spaces, or the user name was not trimmed")
	}
	l.beam(l.h.Input("  "+token+" \n"), "add", "plex", l.px.URL).Want(0, added("Plexy", "plex", l.configPath()), plexAsks)
	l.wantToken("plex", object{"url": l.px.URL, "token": token})
}

func TestAdd_JellyfinWithTheUserGiven(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h.Input(password+"\n"), "add", "jellyfin", l.jf.URL+"/", "--user", user, "--name", "films").Want(0, added("Home", "films", l.configPath()), "")
	wantEqual(t, "config", l.config(), libraryTOML("films", "jellyfin", l.jf.URL, "u1", "jf-1"))
}

func TestAdd_JellyfinWithAnAPIKey(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h.Input(paste), "add", "jellyfin", l.jf.URL, "--api-key").Want(0, added("Home", "jellyfin", l.configPath()), keyAsks)
	wantEqual(t, "config", l.config(), libraryTOML("jellyfin", "jellyfin", l.jf.URL, "", "jf-1"))
	l.wantToken("jellyfin", object{"url": l.jf.URL, "token": token})
	wantEqual(t, "requests for API key", l.jf.paths(), []string{"/System/Info"})
	l.beam(l.h.Input(paste), "add", "jellyfin", l.jf.URL, "--api-key", "--user", "ALICE").Want(0, added("Home", "jellyfin", l.configPath()), keyAsks)
	wantEqual(t, "config for named user", l.config(), libraryTOML("jellyfin", "jellyfin", l.jf.URL, "", "jf-1")+"user = 'u1'\n")
	l.beam(l.h.Input(paste), "add", "jellyfin", l.jf.URL, "--api-key", "--user", "carol").Want(1, "", keyAsks+"beam: no user called 'carol' on that server\n")
}

func TestAdd_Plex(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h.Input(paste), "add", "plex", l.px.URL+"/").Want(0, added("Plexy", "plex", l.configPath()), plexAsks)
	wantEqual(t, "config", l.config(), libraryTOML("plex", "plex", l.px.URL, "", "px-1"))
	requests := l.px.requests()
	var addresses []string
	for _, r := range requests {
		addresses = append(addresses, r.Address)
	}
	wantEqual(t, "Plex addresses", addresses, []string{"/", "/library/sections"})
	if len(requests) == 0 {
		t.Fatal("Plex was never asked")
	}
	got := map[string]string{}
	for k, values := range requests[0].Header {
		if strings.HasPrefix(k, "X-Plex-") {
			if len(values) != 1 {
				t.Errorf("Plex header %s has %d values", k, len(values))
				continue
			}
			got[k] = values[0]
		}
	}
	if got["X-Plex-Token"] != token {
		t.Error("Plex did not receive the pasted token")
	}
	delete(got, "X-Plex-Token")
	wantEqual(t, "Plex headers", got, map[string]string{"X-Plex-Client-Identifier": machineDeviceID(t), "X-Plex-Product": "Beam", "X-Plex-Version": "1"})
}

func TestAdd_AServerUnderAPathWithNoNameOrID(t *testing.T) {
	l := newLibraries(t)
	l.jf.say("/jelly/System/Info", reply{status: 200, body: object{}})
	l.jf.say("/jelly/Users/AuthenticateByName", reply{status: 200, body: object{"AccessToken": token}})
	l.beam(l.h.Input(signIn), "add", "jellyfin", l.jf.URL+"/jelly/").Want(0, added("Jellyfin", "jellyfin", l.configPath()), "")
	wantEqual(t, "config", l.config(), libraryTOML("jellyfin", "jellyfin", l.jf.URL+"/jelly", "", ""))
}

func TestAdd_WhatTheServerRefusesSavesNothing(t *testing.T) {
	l := newLibraries(t)
	for _, c := range []struct {
		args        []string
		typed, asks string
	}{
		{[]string{"jellyfin", l.jf.URL}, "alice\nnope\n", ""},
		{[]string{"jellyfin", l.jf.URL, "--api-key"}, "nope\n", keyAsks},
		{[]string{"plex", l.px.URL}, "nope\n", plexAsks},
	} {
		l.beam(l.h.Input(c.typed), append([]string{"add"}, c.args...)...).Want(1, "", c.asks+"beam: "+refusedSignIn(c.args[1], 401))
	}
	l.px.say("/library/sections", reply{status: 403})
	l.beam(l.h.Input(paste), "add", "plex", l.px.URL).Want(1, "", plexAsks+"beam: "+refusedSignIn(l.px.URL, 403))
	l.jf.say("/Users/AuthenticateByName", reply{body: object{"User": object{"Id": "u1"}}})
	l.beam(l.h.Input(signIn), "add", "jellyfin", l.jf.URL).Want(1, "", "beam: the server didn't hand out a token\n")
	absent(t, l.configPath())
	absent(t, l.keys())
}

func TestAdd_ARedirectedSignInIsntSentOn(t *testing.T) {
	l := newLibraries(t)
	other := jellyfin(t)
	const path = "/Users/AuthenticateByName"
	for _, code := range []int{307, 308} {
		for _, to := range []string{other.URL + path, "/elsewhere"} {
			l.jf.clearRequests()
			l.jf.say(path, reply{status: code, redirect: to})
			l.beam(l.h.Input(signIn), "add", "jellyfin", l.jf.URL).Want(1, "", fmt.Sprintf("beam: %s answered HTTP %d\n", l.jf.URL, code))
			wantEqual(t, "original requests", l.jf.paths(), []string{path})
			if len(other.requests()) != 0 {
				t.Error("sign-in reached a redirected server")
			}
		}
	}
	absent(t, l.keys())
}

func TestAdd_NothingTyped(t *testing.T) {
	l := newLibraries(t)
	for _, c := range []struct {
		args          []string
		typed, stderr string
	}{
		{[]string{"jellyfin", l.jf.URL}, "", "beam: no user given\n"},
		{[]string{"jellyfin", l.jf.URL}, "  \npw\n", "beam: no user given\n"},
		{[]string{"jellyfin", l.jf.URL, "--api-key"}, "\n", keyAsks + "beam: no API key given\n"},
		{[]string{"plex", l.px.URL}, "", plexAsks + "beam: no token given\n"},
	} {
		l.beam(l.h.Input(c.typed), append([]string{"add"}, c.args...)...).Want(1, "", c.stderr)
	}
	if len(l.jf.paths())+len(l.px.paths()) != 0 {
		t.Error("nothing typed still reached a server")
	}
}

func TestAdd_WhatsRefusedBeforeAnythingIsAsked(t *testing.T) {
	l := newLibraries(t)
	url := l.px.URL
	const example = " (like http://192.168.1.10:8096)\n"
	for _, c := range []struct {
		args   []string
		stderr string
	}{
		{nil, addUsage},
		{[]string{"plex"}, addUsage},
		{[]string{"emby", url}, addUsage},
		{[]string{"plex", "ftp://h"}, "beam: not a server address: 'ftp://h'" + example},
		{[]string{"plex", "myserver"}, "beam: not a server address: 'myserver'" + example},
		{[]string{"plex", "http://"}, "beam: not a server address: 'http://'" + example},
		{[]string{"plex", "http://["}, "beam: not a server address" + example},
		{[]string{"plex", "http://[::1"}, "beam: not a server address" + example}, // a whole address, its ] left out
		{[]string{"plex", "http://h:99999"}, "beam: not a server address: 'http://h:99999'\n"},
		{[]string{"plex", "http://h:x"}, "beam: not a server address: 'http://h:x'\n"},
		{[]string{"plex", "http://me:pw@h"}, "beam: give the server's address alone, without a user, password or ?query\n"},
		{[]string{"plex", "http://h/?X-Plex-Token=1"}, "beam: give the server's address alone, without a user, password or ?query\n"},
		{[]string{"plex", "http://h/#x"}, "beam: give the server's address alone, without a user, password or ?query\n"},
		{[]string{"plex", url, "--api-key"}, "beam: unknown option '--api-key' (rimokon library --help)\n"},
		{[]string{"plex", url, "--name"}, "beam: unknown option '--name' (rimokon library --help)\n"},
		{[]string{"plex", url, "more"}, "beam: unknown option 'more' (rimokon library --help)\n"},
		{[]string{"plex", url, "--name", "My Films"}, "beam: a library's name is lowercase letters, digits and _, not 'My Films'\n"},
		{[]string{"plex", url, "--name", ""}, "beam: a library's name is lowercase letters, digits and _, not ''\n"},
	} {
		l.beam(l.h.Input(paste), append([]string{"add"}, c.args...)...).Want(1, "", c.stderr)
	}
	if len(l.px.paths()) != 0 {
		t.Error("invalid arguments reached Plex")
	}
	absent(t, l.configPath())
}

func TestAdd_AgainForTheSameServerKeepsItsPlaces(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	other := object{"/v/a.mkv": object{"pos": float64(60), "dur": float64(0)}, "library:pxx:1": object{"pos": float64(60), "dur": float64(0)}}
	all := object{"/v/a.mkv": other["/v/a.mkv"], "library:pxx:1": other["library:pxx:1"], "library:px:32": object{"pos": float64(900), "dur": float64(1800)}}
	l.writeJSON(l.positionsPath(), all)
	l.add("px")
	wantEqual(t, "positions", decodeObject(t, l.read(l.positionsPath())), all)
	l.h.ConfigTOML("[library.px]\nkind = 'plex'\nurl = '" + (l.px.URL) + "'\n")
	l.add("px")
	wantEqual(t, "positions for pre-ID library", decodeObject(t, l.read(l.positionsPath())), all)
	l.px.say("/", reply{body: func(a asked) any {
		if !strings.Contains(a.Header.Get("Accept"), "application/json") {
			return []byte(plexXML)
		}
		return object{"MediaContainer": object{"friendlyName": "Plexy", "machineIdentifier": "px-2"}}
	}})
	l.add("px")
	wantEqual(t, "other server's positions", decodeObject(t, l.read(l.positionsPath())), other)
	info, err := os.Stat(l.positionsPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("positions should have mode 0600 (%v)", err)
	}
	wantEqual(t, "new server config", l.config(), libraryTOML("px", "plex", l.px.URL, "", "px-2"))
}

func TestAdd_AReadOnlyConfigThatSetsIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	l := newLibraries(t)
	line := libraryTOML("px", "plex", l.px.URL, "", "px-1")
	store := l.h.Path("store/config")
	l.write(store, line)
	for path, mode := range map[string]os.FileMode{store: 0o444, filepath.Dir(store): 0o555} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if err := os.Chmod(filepath.Dir(store), 0o755); err != nil {
			t.Error(err)
		}
	})
	if err := os.Symlink(store, l.configPath()); err != nil {
		t.Fatal(err)
	}
	stderr := fmt.Sprintf("beam: your config (%s) is read-only (e.g. managed by home-manager) and sets this; edit it there\n", l.configPath())
	l.beam(l.h.Input(paste), "add", "plex", l.px.URL, "--name", "px").Want(1, "", stderr)
	l.beam(l.h, "remove", "px").Want(1, "", stderr)
	if len(l.px.paths()) != 0 {
		t.Error("read-only library reached the server")
	}
	l.beam(l.h.Input(paste), "add", "plex", l.px.URL, "--name", "two").Want(0, added("Plexy", "two", l.learnedPath()), plexAsks)
	wantEqual(t, "learned library", l.read(l.learnedPath()), "BEAM_LIBRARY_two='plex "+l.px.URL+" server=px-1'\n")
	l.beam(l.h, "remove", "two").Want(0, "removed the library two\n", "")
	wantEqual(t, "learned after removal", strings.TrimSpace(l.read(l.learnedPath())), "")
	wantEqual(t, "read-only config", l.config(), line)
}

func TestAdd_AConfigThatCantBeSavedLeavesTheLibraryAsItWas(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("px")
	l.token("px", object{"url": l.px.URL, "token": "the-old-one"})
	before := l.read(l.keys("px.token"))
	if err := os.Remove(l.configPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(l.configPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"px", "new"} {
		r := l.beam(l.h.Input(paste), "add", "plex", l.px.URL, "--name", name)
		if r.Code == 0 || r.Out != "" {
			t.Errorf("add: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
	}
	wantEqual(t, "old token file", l.read(l.keys("px.token")), before)
	absent(t, l.keys("new.token"))
}
