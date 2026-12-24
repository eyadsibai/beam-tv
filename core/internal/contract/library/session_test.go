//go:build linux || darwin

package library

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// Jellyfin 10.11.6 revokes the password-issued tokens for a user and device ID
// when that same identity signs in again. These servers share one account even
// when reached at different addresses. The returned token must keep its device ID.
type jellyfinSessions struct {
	mu          sync.Mutex
	live        map[string]string
	logouts     []string
	issued      int
	failLogout  string
	allowPasted bool
	machine     string
	content     func(asked) (int, any)
}

func newSessionLibraries(t *testing.T) (*libraries, *jellyfinSessions) {
	sessions := &jellyfinSessions{
		live:    make(map[string]string),
		machine: machineDeviceID(t),
		content: jellyfinContent(),
	}
	l := newLibrariesWith(t, func(t *testing.T) *server {
		return newServer(t, sessions.answer)
	})
	return l, sessions
}

func authField(a asked, key string) string {
	_, rest, ok := strings.Cut(a.Header.Get("Authorization"), key+`="`)
	if !ok {
		return ""
	}
	field, _, _ := strings.Cut(rest, `"`)
	return field
}

func (s *jellyfinSessions) answer(a asked) (int, any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	device := authField(a, "DeviceId")
	credential := authField(a, "Token")
	if a.Path == "/Users/AuthenticateByName" {
		if !jellyfinPassword(a) || device == "" {
			return 401, object{}
		}
		for issued, id := range s.live {
			if strings.EqualFold(id, device) {
				delete(s.live, issued)
			}
		}
		s.issued++
		credential = token + "-" + strconv.Itoa(s.issued)
		s.live[credential] = device
		return 200, object{"AccessToken": credential, "User": object{"Id": "u1", "Name": "Alice"}}
	}
	if credential == token { // the user's API key, separate from their device sessions
		if device != s.machine {
			return 401, object{}
		}
	} else {
		issuedFor := s.live[credential]
		if issuedFor == "" || issuedFor != device && !(s.allowPasted && device == s.machine) {
			return 401, object{}
		}
	}
	if a.Path == "/Sessions/Logout" && a.Method == http.MethodPost {
		s.logouts = append(s.logouts, credential)
		if credential == token {
			return 403, object{}
		}
		if credential == s.failLogout {
			return 500, object{}
		}
		delete(s.live, credential)
	}
	return s.content(a)
}

func (s *jellyfinSessions) has(credential string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[credential] != ""
}

func (s *jellyfinSessions) loggedOut(credential string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.logouts, credential)
}

func (l *libraries) saved(name string) (data []byte, credential string) {
	l.t.Helper()
	data, err := os.ReadFile(l.keys(name + ".token"))
	if err != nil {
		l.t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		l.t.Fatal("invalid saved token JSON")
	}
	credential, ok := record["token"].(string)
	if !ok || credential == "" {
		l.t.Fatal("no saved credential")
	}
	return data, credential
}

func (l *libraries) addPassword(name, address string) *contract.Result {
	l.t.Helper()
	return l.beam(l.h.Input(password+"\n"), "add", "jellyfin", address, "--name", name, "--user", user)
}

func (l *libraries) signedIn(name string) {
	l.t.Helper()
	if got := l.rows(l.h, "recent", "--library", name); len(got) != 2 || got[0]["id"] == nil {
		l.t.Errorf("%s returned %d items, want 2", name, len(got))
	}
}

func (l *libraries) requireAdd(name, address string) {
	l.t.Helper()
	r := l.addPassword(name, address)
	if r.Code != 0 || r.Err != "" || !strings.HasPrefix(r.Out, "added Home as the library "+name+" ") {
		l.t.Fatalf("library add %s failed: exit %d, stdout %q, stderr %q", name, r.Code, r.Out, r.Err)
	}
}

func TestSecondJellyfinSignInKeepsExistingLibrary(t *testing.T) {
	for _, name := range []string{"same-address", "different-address"} {
		t.Run(name, func(t *testing.T) {
			l, sessions := newSessionLibraries(t)
			l.requireAdd("one", l.jf.URL)
			before, first := l.saved("one")
			l.signedIn("one")
			address := l.jf.URL
			if name == "different-address" {
				address = newServer(t, sessions.answer).URL
			}
			l.requireAdd("two", address)
			after, _ := l.saved("one")
			_, second := l.saved("two")
			if !slices.Equal(before, after) || first == second {
				t.Error("the second add changed the first library's saved credential")
			}
			l.signedIn("one")
			l.signedIn("two")
			l.beam(l.h, "remove", "two").Want(0, "removed the library two\n", "")
			if sessions.has(second) || !sessions.has(first) || !sessions.loggedOut(second) {
				t.Error("removing the second library didn't end just its own sign-in")
			}
			l.signedIn("one")
		})
	}
}

func TestFailedJellyfinReplacementKeepsExistingLibrary(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	before, first := l.saved("one")
	conf := l.h.Path("config/beam/config.toml")
	oldConfig, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	l.failSave()
	r := l.addPassword("one", l.jf.URL)
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "couldn't save the library") || strings.Contains(r.Err, "couldn't clean up") {
		t.Fatalf("replacing the library: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	after, _ := l.saved("one")
	if got, err := os.ReadFile(conf); err != nil || !slices.Equal(got, oldConfig) || !slices.Equal(before, after) {
		t.Error("failed save changed the established library")
	}
	if !sessions.loggedOut(token+"-2") || sessions.has(token+"-2") {
		t.Error("the failed add did not clean up its newly issued session")
	}
	l.signedIn("one")
	if !sessions.has(first) || sessions.loggedOut(first) {
		t.Error("the failed replacement invalidated the established session")
	}
}

func TestJellyfinUpgradeKeepsOldSessionsAndAPIKeys(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	legacy := token + "-legacy"
	sessions.mu.Lock()
	sessions.live[legacy] = machineDeviceID(t)
	sessions.mu.Unlock()
	l.h.ConfigTOML("[library.legacy]\nkind = 'jellyfin'\nurl = '" + (l.jf.URL) + "'\nuser = 'u1'\nserver = 'jf-1'\n[library.key]\nkind = 'jellyfin'\nurl = '" + (l.jf.URL) + "'\nuser = 'u1'\nserver = 'jf-1'\n")
	if err := os.MkdirAll(l.keys(), 0o700); err != nil {
		t.Fatal(err)
	}
	l.token("legacy", object{"url": l.jf.URL, "token": legacy, "session": true})
	l.token("key", object{"url": l.jf.URL, "token": token})
	oldSession, _ := l.saved("legacy")
	oldKey, _ := l.saved("key")
	l.signedIn("legacy")
	l.signedIn("key")
	l.requireAdd("new", l.jf.URL)
	for name, before := range map[string][]byte{"legacy": oldSession, "key": oldKey} {
		got, _ := l.saved(name)
		if !slices.Equal(got, before) {
			t.Errorf("old %s token file changed", name)
		}
		l.signedIn(name)
	}
	l.beam(l.h, "remove", "legacy").Want(0, "removed the library legacy\n", "")
	l.beam(l.h, "remove", "key").Want(0, "removed the library key\n", "")
	if sessions.has(legacy) || !sessions.loggedOut(legacy) || sessions.loggedOut(token) {
		t.Error("removing the old session and API key did not preserve their ownership")
	}
	l.signedIn("new")
}

func TestJellyfinReplacementEndsUnusedPasswordSession(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	_, first := l.saved("one")
	l.requireAdd("one", l.jf.URL)
	_, second := l.saved("one")
	if first == second || sessions.has(first) || !sessions.loggedOut(first) || !sessions.has(second) {
		t.Error("a successful replacement must sign out the old unused password session")
	}
	l.signedIn("one")
}

func TestJellyfinReplacementKeepsNewLibraryWhenOldLogoutFails(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	_, first := l.saved("one")
	sessions.mu.Lock()
	sessions.failLogout = first
	sessions.mu.Unlock()
	r := l.addPassword("one", l.jf.URL)
	if r.Code != 0 || !strings.HasPrefix(r.Out, "added Home as the library one ") ||
		r.Err != "beam: couldn't clean up the previous Jellyfin sign-in; check Dashboard > Devices\n" {
		t.Errorf("replacing the library: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	_, second := l.saved("one")
	if first == second || !sessions.has(first) || !sessions.loggedOut(first) || !sessions.has(second) {
		t.Error("logout failure should keep the new credential and report the old live session")
	}
	l.signedIn("one")
}

func TestJellyfinReplacingAnAPIKeyDoesNotRevokeIt(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.h.ConfigTOML("[library.one]\nkind = 'jellyfin'\nurl = '" + (l.jf.URL) + "'\nuser = 'u1'\nserver = 'jf-1'\n")
	if err := os.MkdirAll(l.keys(), 0o700); err != nil {
		t.Fatal(err)
	}
	l.token("one", object{"url": l.jf.URL, "token": token})
	l.signedIn("one")
	l.requireAdd("one", l.jf.URL)
	if sessions.loggedOut(token) {
		t.Error("replacing the API key tried to revoke it")
	}
	l.signedIn("one")
}

func TestJellyfinReplacementAndRemovalPreserveSharedSessions(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	before, first := l.saved("one")
	var lines []string
	for _, name := range []string{"one", "two", "three"} {
		lines = append(lines, libraryTOML(name, "jellyfin", l.jf.URL, "u1", "jf-1"))
		if name != "one" {
			l.h.File("config/beam/keys/library/"+name+".token", string(before), 0o600)
		}
	}
	l.h.ConfigTOML(strings.Join(lines, "\n"))
	l.beam(l.h, "remove", "three").Want(0, "removed the library three\n", "")
	l.signedIn("one")
	l.requireAdd("one", l.jf.URL)
	l.signedIn("two")
	l.signedIn("one")
	l.beam(l.h, "remove", "two").Want(0, "removed the library two\n", "")
	if sessions.has(first) || !sessions.loggedOut(first) {
		t.Error("the old shared session remained after removing its last library")
	}
	l.signedIn("one")
}

// Both modifications must wait for the same cross-process lock. While another
// command holds it, authentication may finish, but the old record must stay
// intact. After release, either command can win, with a corresponding complete
// token/config pair and a usable sign-in if it is still configured.
func TestConcurrentLibraryMutationsWaitForOneLock(t *testing.T) {
	l, _ := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	before, _ := l.saved("one")
	conf := l.h.Path("config/beam/config.toml")
	oldConfig, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(l.h.Path("state/beam/libraries.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	add := l.h.Start("library", "add", "jellyfin", l.jf.URL, "--name", "one", "--user", user)
	add.Write(password + "\n")
	add.CloseInput()
	l.h.Until("the second password sign-in", func() bool {
		return slices.Contains(l.jf.paths()[2:], "/Users/AuthenticateByName")
	})
	remove := l.h.Start("library", "remove", "one")
	remove.CloseInput()
	// Give either ready command a chance to finish. Both must still be waiting until
	// the held flock is released; none may write the token or forget the library.
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if add.Ended() || remove.Ended() {
			t.Fatal("a library modification completed while another held its lock")
		}
		if got, err := os.ReadFile(l.keys("one.token")); err != nil || !slices.Equal(got, before) {
			t.Fatal("a library token changed while another held the mutation lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, err := os.ReadFile(conf); err != nil || !slices.Equal(got, oldConfig) {
		t.Fatal("the library settings changed while another held the mutation lock")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if r := add.Wait(); r.Code != 0 || r.Err != "" {
		t.Errorf("add did not finish cleanly: exit %d, stderr %q", r.Code, r.Err)
	}
	remove.Wait().Want(0, "removed the library one\n", "")
	cfg, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfg), "[library.one]") {
		l.signedIn("one")
	} else if _, err := os.Stat(l.keys("one.token")); !os.IsNotExist(err) {
		t.Error("removing the library left behind a token")
	}
}

// A token pasted by the user may be a session token from Jellyfin. Its check must
// occur after any older library operation has completed its logout.
func TestPastedJellyfinTokenChecksAfterOngoingLogout(t *testing.T) {
	l, sessions := newSessionLibraries(t)
	l.requireAdd("one", l.jf.URL)
	_, old := l.saved("one")
	sessions.mu.Lock()
	sessions.allowPasted = true
	sessions.mu.Unlock()
	logoutStarted, release := make(chan struct{}), make(chan struct{})
	pastedChecked := make(chan struct{})
	var released sync.Once
	releaseLogout := func() { released.Do(func() { close(release) }) }
	defer releaseLogout()
	l.jf.mu.Lock()
	l.jf.beforeAnswer = func(a asked) {
		if a.Path == "/Sessions/Logout" {
			close(logoutStarted)
			<-release
		}
	}
	l.jf.beforeReply = func(a asked) {
		if a.Path == "/System/Info" && authField(a, "Token") == old {
			close(pastedChecked)
		}
	}
	l.jf.mu.Unlock()
	remove := l.h.Start("library", "remove", "one")
	remove.CloseInput()
	select {
	case <-logoutStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("removing the library never tried to sign out")
	}

	add := l.h.Start("library", "add", "jellyfin", l.jf.URL, "--name", "two", "--api-key")
	l.h.Until("the API key prompt", func() bool { return strings.Contains(add.Err(), "A Jellyfin API key") })
	add.Write(old + "\n")
	add.CloseInput()
	// If a check gets through while logout is paused, let it get the still-valid
	// answer, then revoke that token. A serialized check instead waits for logout.
	select {
	case <-pastedChecked:
	case <-time.After(time.Second):
	}
	releaseLogout()
	remove.Wait().Want(0, "removed the library one\n", "")
	r := add.Wait()
	l.shown = append(l.shown, r.Out, r.Err)
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "refused Rimokon's sign-in (HTTP 401)") {
		t.Errorf("add should refuse the revoked token: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if _, err := os.Stat(l.keys("two.token")); !os.IsNotExist(err) {
		t.Error("a token was saved after another operation revoked it")
	}
}
