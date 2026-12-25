// Package library is the Jellyfin and Plex servers Beam plays from: which are set up (a line
// in the config and a token in a file of its own), what's on them, and what the caster needs
// to play an item. beam library is in the cli package; it and the caster share this.
//
// It answers as the Python library.py did: internal/contract/library holds the command to
// that, and tests/library_corpus.json what the caster asks.
//
// The libraries are read from the settings' text. The beam library command validates the
// plain settings and exports them before calling this package, including proxy settings.
//
// A token goes to the address it was saved for and nowhere else. It's in no error: an error
// names the server's scheme and host only.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// SrcPrefix starts an item's name, as the queue and the saved positions have it:
// library:<library>:<id>
const SrcPrefix = "library:"

// Error is something to tell the user.
type Error struct {
	Msg    string
	Status int    // the server's HTTP status, 0 when it isn't about one
	ForLog string // what the log says instead, when Msg names what it mustn't (a title, a library)
}

func (e *Error) Error() string { return e.Msg }

func fail(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

// LogText is what the log says of err: nothing that names a library or an item.
func LogText(err error) string {
	var e *Error
	if errors.As(err, &e) && e.ForLog != "" {
		return e.ForLog
	}
	var unsafe config.Unsafe
	if errors.As(err, &unsafe) {
		return "the settings aren't changed: " + unsafe.ForLog()
	}
	var notPlain config.NotPlain
	if errors.As(err, &notPlain) {
		return notPlain.ForLog()
	}
	return err.Error()
}

// Library is one that's set up.
type Library struct {
	Name, Kind, URL string
	User            string // Jellyfin's id of the user it's for, "" for none
	Server          string // the server's own id, "" for one saved before Beam knew them
}

// DLNAKind is a ContentDirectory library, independent of the playback device.
const DLNAKind = "dlna"

// Kinds are the library servers with token-based API adapters. DLNA registers separately.
var Kinds = []string{"jellyfin", "plex"}

// All are the libraries in the settings, in their order there.
func All() ([]Library, error) {
	s, err := config.Settings()
	if err != nil {
		return nil, err
	}
	return fromSettings(s), nil
}

// AllFrom lists the libraries from a caller's already validated settings snapshot.
func AllFrom(s *config.Dict) []Library { return fromSettings(s) }

func fromSettings(s *config.Dict) []Library {
	var libs []Library
	for _, key := range s.Keys() {
		name, ok := strings.CutPrefix(key, config.LibraryPrefix)
		record := s.Record(key)
		kind, url := record.Value("kind"), record.Value("url")
		if !ok || !config.IsName(name) || url == "" || !(kind == DLNAKind || slices.Contains(Kinds, kind)) {
			continue
		}
		if kind != DLNAKind {
			url = strings.TrimRight(url, "/")
		}
		l := Library{Name: name, Kind: kind, URL: url, User: record.Value("user"), Server: record.Value("server")}
		libs = append(libs, l)
	}
	return libs
}

// Setting is the library's line in the config, without its name.
func (l Library) Setting() string {
	s := l.Kind + " " + l.URL
	if l.User != "" {
		s += " user=" + l.User
	}
	if l.Server != "" {
		s += " server=" + l.Server
	}
	return s
}

// Identity is what tells this library's server from another one given the same name later:
// the server's own id, or its address for a library saved without one.
func (l Library) Identity() string {
	if l.Kind == DLNAKind {
		return fmt.Sprintf("dlna-%x", sha256.Sum256([]byte(l.URL+"\x00"+l.Server)))
	}
	if l.Server != "" {
		return l.Server
	}
	return l.URL
}

// SameServer says whether recorded, an Identity from before, is still this library's server.
// One recorded as an address, before the id was known, matches that address.
func (l Library) SameServer(recorded string) bool {
	return recorded == l.Identity() || l.Kind != DLNAKind && recorded == l.URL
}

// Pick is the library want names (the start of its name will do), or the only one when want is "".
func Pick(want string) (Library, error) {
	libs, err := All()
	if err != nil {
		return Library{}, err
	}
	return PickFrom(want, libs)
}

// PickFrom selects from the libraries already resolved by the caller.
func PickFrom(want string, libs []Library) (Library, error) {
	if len(libs) == 0 {
		return Library{}, fail("no library set up; add one: rimokon library add jellyfin|plex URL")
	}
	var names []string
	for _, l := range libs {
		names = append(names, l.Name)
	}
	if want == "" {
		if len(libs) == 1 {
			return libs[0], nil
		}
		return Library{}, &Error{Msg: "which library? --library NAME (" + strings.Join(names, ", ") + ")",
			ForLog: "which library? --library NAME"}
	}
	name, err := config.Pick(want, names, "library")
	if err != nil {
		return Library{}, &Error{Msg: err.Error(), ForLog: "no such library"}
	}
	return libs[slices.Index(names, name)], nil
}

// CheckURL is a server's address as it's saved: http(s)://host[:port][/path], without the / at
// its end. One with a user, a password, a query or a fragment is refused.
func CheckURL(given string) (string, error) {
	const like = " (like http://192.168.1.10:8096)"
	u, err := py.SplitURL(py.Strip(given))
	if err != nil {
		return "", fail("not a server address%s", like)
	}
	if strings.ContainsFunc(py.Strip(given), func(r rune) bool { return py.IsSpace(r) || !unicode.IsPrint(r) }) {
		return "", fail("not a server address: %s%s", py.Repr(given), like) // its line in the config is words
	}
	user, _, _ := strings.Cut(u.Netloc, "@")
	switch {
	case u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return "", fail("not a server address: %s%s", py.Repr(given), like)
	case strings.Contains(u.Netloc, "@") && user != "" || u.Query != "" || u.Fragment != "":
		return "", fail("give the server's address alone, without a user, password or ?query")
	}
	if _, ok := port(u); !ok {
		return "", fail("not a server address: %s", py.Repr(given))
	}
	return u.Scheme + "://" + u.Netloc + strings.TrimRight(u.Path, "/"), nil
}

// ---------- the token ----------

// TokenFile isn't beside the TVs' keys: beam forget NAME removes keys/NAME.*, and a TV and a
// library may share a name.
func TokenFile(name string) string {
	return config.SecretFile(filepath.Join("library", name+".token"))
}

func readToken(name string) *py.Object {
	data, err := os.ReadFile(TokenFile(name))
	if err != nil {
		return nil
	}
	return parseToken(data)
}

func parseToken(data []byte) *py.Object {
	v, err := py.Load(data)
	if err != nil {
		return nil
	}
	return py.AsObject(v)
}

// tokenForCleanup distinguishes a missing credential from one we cannot reliably read.
// Signing out a token that might still be in use is worse than leaving an old session.
func tokenForCleanup(name string) (*py.Object, error) {
	path := TokenFile(name)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, fail("couldn't check the saved library tokens")
	}
	record := parseToken(data)
	url, _ := record.Get("url").(string)
	token, _ := record.Get("token").(string)
	if record == nil || url == "" || token == "" {
		return nil, fail("couldn't check the saved library tokens")
	}
	return record, nil
}

// Token is the library's token, "" when none was saved for its address.
func (l Library) Token() string {
	token, _ := l.savedCredentials(readToken(l.Name))
	return token
}

// savedCredentials reads the identity together with its token, from the same URL-bound
// record. Legacy sessions and user-provided API keys use the original machine identity.
func (l Library) savedCredentials(o *py.Object) (token, deviceID string) {
	if l.Kind == DLNAKind {
		return "", ""
	}
	if url, _ := o.Get("url").(string); url != l.URL || !py.Truthy(o.Get("token")) {
		return "", ""
	}
	token = py.Str(o.Get("token"))
	rimokonlog.NoteSecret(token)
	if l.Kind == "jellyfin" && o.Get("session") == true {
		id, _ := o.Get("device_id").(string)
		if decoded, err := hex.DecodeString(id); len(decoded) == 16 && err == nil {
			deviceID = id
		}
	}
	return token, deviceID
}

// SaveToken saves a token with the address it's for, in one file, so a reader never pairs one
// server's address with another's token while a library is replaced.
func (l Library) SaveToken(token string, session bool) error {
	return l.saveToken(token, session, "")
}

func (l Library) saveToken(token string, session bool, deviceID string) error {
	o := py.NewObject().Set("url", l.URL).Set("token", token)
	if session {
		o.Set("session", true)
		if deviceID != "" {
			o.Set("device_id", deviceID)
		}
	}
	return config.WritePrivate(TokenFile(l.Name), []byte(py.Dumps(o, true)+"\n"))
}

// ---------- items ----------

// ParseSrc reads an item's name: library:NAME:ID or NAME:ID, or an ID alone with one library.
// library:ID is NAME:ID for a library called library.
func ParseSrc(src string) (l Library, id string, err error) {
	s := src
	if rest, ok := strings.CutPrefix(src, SrcPrefix); ok && strings.Contains(rest, ":") {
		s = rest
	}
	name := ""
	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		name, s = s[:i], s[i+1:]
	}
	if l, err = Pick(name); err != nil {
		return Library{}, "", err
	}
	if l.Kind == DLNAKind {
		if _, err := dlna.DecodeID(s); err != nil {
			return Library{}, "", err
		}
	} else if !isID(s) {
		return Library{}, "", &Error{Msg: "not a library item: " + py.Repr(src) + " (see: rimokon library search)",
			ForLog: "not a library item"}
	}
	return l, s, nil
}

func isID(s string) bool {
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return s != "" && len(s) <= 64
}

// Src is an item's whole name.
func (l Library) Src(id string) string { return SrcPrefix + l.Name + ":" + id }

// ---------- the places cast remembers ----------

func positionsFile() string {
	return filepath.Join(filepath.Dir(config.StateDir()), "cast", "positions.json")
}

func positions() *py.Object {
	data, err := os.ReadFile(positionsFile())
	if err != nil {
		return nil
	}
	v, _ := py.Load(data)
	return py.AsObject(v)
}

// ForgetPositions drops the places remembered for the library's items: its name now means
// another server, whose ids are other videos.
func (l Library) ForgetPositions() error {
	all := positions()
	if all == nil {
		return nil
	}
	keep := py.NewObject()
	for _, k := range all.Keys {
		if !strings.HasPrefix(k, l.Src("")) {
			keep.Set(k, all.Get(k))
		}
	}
	if len(keep.Keys) == len(all.Keys) {
		return nil
	}
	return config.WritePrivate(positionsFile(), []byte(py.Dumps(keep, true)))
}

const resumeMin, resumeTail = 30, 60 // go on only past 30 s and more than 60 s before the end

func worthResuming(pos, length float64) bool {
	return pos >= resumeMin && (length == 0 || pos < length-resumeTail)
}

// resumeAt is where to go on with a video the server says was stopped at pos.
func resumeAt(pos, length float64) int {
	if worthResuming(pos, length) {
		return int(pos)
	}
	return 0
}

// remembered is the place cast remembers for an item, as its file has it; nil for none.
func remembered(all *py.Object, src string) any {
	o := py.AsObject(all.Get(src))
	if o == nil {
		return nil
	}
	n := map[string]py.Number{"pos": "0", "dur": "0"}
	for k := range n {
		if o.Has(k) {
			v, ok := o.Get(k).(py.Number)
			if !ok {
				return nil // not one cast wrote
			}
			n[k] = v
		}
	}
	if worthResuming(n["pos"].Float(), n["dur"].Float()) {
		return n["pos"]
	}
	return 0
}

// ---------- setting one up, and forgetting it ----------

// LockMutation serializes edits and session cleanup across all library names in this home.
// Hold it before reading a library that will be replaced or removed, until cleanup is done.
// The settings lock can then be taken by SaveLibrary or DropLibrary.
func LockMutation(ctx context.Context) (func(), error) {
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	unlock, err := config.LockState(wait, "libraries.lock")
	if err != nil {
		return nil, unsaved("couldn't lock the libraries: ", err)
	}
	return unlock, nil
}

// SaveHeld sets the library up, in place of one of that name: its token, then its line in the
// config; where is the file that's in. When the line can't be saved the token goes back to what
// it was. session: Beam signed in with a password to get the token. An old password session
// is returned for cleanup only after both the token and the settings have been saved.
// The caller holds LockMutation.
func (s *Server) SaveHeld(session bool) (where string, replaced *Server, err error) {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return "", nil, err
	}
	libs := fromSettings(snapshot.Values)
	before, readErr := os.ReadFile(TokenFile(s.Name))
	if readErr != nil && !os.IsNotExist(readErr) {
		return "", nil, unsaved("couldn't save the library: ", readErr)
	}
	if err := s.saveToken(s.token, session, s.deviceID); err != nil {
		return "", nil, unsaved("couldn't save the library: ", err)
	}
	if where, err = config.SaveLibrary(s.Name, s.Setting()); err != nil {
		var rollback error
		if readErr == nil {
			rollback = config.WritePrivate(TokenFile(s.Name), before)
		} else {
			rollback = os.Remove(TokenFile(s.Name))
			if errors.Is(rollback, os.ErrNotExist) {
				rollback = nil
			}
		}
		return "", nil, unsavedRollback("couldn't save the library: ", err, rollback)
	}
	for _, old := range libs {
		if old.Name != s.Name {
			continue
		}
		if old.Kind == "jellyfin" && readErr == nil {
			record := parseToken(before)
			if record.Get("session") == true {
				replaced = old.withSavedToken(record)
			}
		}
		if !s.SameServer(old.Identity()) {
			// The library is set up: a place kept for another server's video is no reason to say it isn't
			s.ForgetPositions()
		}
	}
	return where, replaced, nil
}

// ForgetHeld removes the library's token, then its line. A token that can't go leaves the library
// set up, and a line that can't go puts the token back, so it can be tried again.
// The caller holds LockMutation.
func (l Library) ForgetHeld() error {
	before, readErr := os.ReadFile(TokenFile(l.Name))
	if readErr != nil && !os.IsNotExist(readErr) {
		return fail("couldn't remove its token (%s): %s", TokenFile(l.Name), describeOS(readErr))
	}
	if err := os.Remove(TokenFile(l.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail("couldn't remove its token (%s): %s", TokenFile(l.Name), describeOS(err))
	}
	if err := config.DropLibrary(l.Name); err != nil {
		var rollback error
		if readErr == nil {
			rollback = config.WritePrivate(TokenFile(l.Name), before)
		}
		return unsavedRollback("couldn't remove the library: ", err, rollback)
	}
	return nil
}

// describeOS is an error in the system's words, without the call and the path Go puts before them.
func describeOS(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		if why, ok := py.OSError(pe.Err); ok && strings.Contains(why, "] ") {
			_, why, _ = strings.Cut(why, "] ")
			return why
		}
	}
	return config.Describe(err)
}

// unsaved is a change of the settings or the token that failed; the log's text names no setting.
func unsaved(what string, err error) *Error {
	e := &Error{Msg: what + describeOS(err)}
	var unsafe config.Unsafe
	if errors.As(err, &unsafe) {
		e.ForLog = what + unsafe.ForLog()
	}
	var notPlain config.NotPlain
	if errors.As(err, &notPlain) {
		e.ForLog = what + notPlain.ForLog()
	}
	return e
}

func unsavedRollback(what string, err, rollback error) error {
	e := unsaved(what, err)
	if rollback != nil {
		e.Msg += " (and couldn't restore the library token)"
		e.ForLog = what + "couldn't restore the library token"
	}
	return e
}
