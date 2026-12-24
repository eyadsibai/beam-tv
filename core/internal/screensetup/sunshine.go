package screensetup

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

const (
	localhost = "127.0.0.1" // Sunshine's web API: this computer's, never any other
	basePort  = 47989       // Sunshine's `port`; its web pages are on the next one
)

// ---------- Sunshine's files ----------

// sunshineConf is sunshine.conf's settings: beam screen passes them on to the Sunshine it runs.
func sunshineConf(dir string) map[string]string {
	conf := map[string]string{}
	text, _ := os.ReadFile(filepath.Join(dir, "sunshine.conf"))
	for _, line := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			conf[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return conf
}

// confFile is a file sunshine.conf names, else the default: relative to Sunshine's folder, as
// Sunshine reads it.
func (s *Setup) confFile(key, def string) string {
	p := s.conf[key]
	if p == "" {
		p = def
	}
	if p = py.ExpandUser(p); filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(s.Sunshine, p)
}

func (s *Setup) webPort() int {
	if n, err := strconv.Atoi(s.conf["port"]); err == nil {
		return n + 1
	}
	return basePort + 1
}

func (s *Setup) stateFile() string { return s.confFile("file_state", "sunshine_state.json") }

// credsFile: Sunshine keeps its login in the state file, unless credentials_file says otherwise.
func (s *Setup) credsFile() string {
	if s.conf["credentials_file"] == "" {
		return s.stateFile()
	}
	return s.confFile("credentials_file", "")
}

// readObject is a JSON file's object: empty when there's no file, and an error when it holds
// anything else (null too).
func readObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var o map[string]any
	if err == nil {
		err = json.Unmarshal(data, &o)
	}
	if err == nil && o == nil {
		err = errors.New(path + " holds no JSON object")
	}
	return o, err
}

// loginSet says whether Sunshine has a login. Only whether there's a username: the rest is a
// hash, and stays where it is.
func (s *Setup) loginSet() (bool, error) {
	o, err := readObject(s.credsFile())
	name, _ := o["username"].(string)
	return name != "", err
}

// pairedClients are the names of the Moonlights that Sunshine has paired, from its state file
// (which needs no login).
func (s *Setup) pairedClients() (names []string, err error) {
	o, err := readObject(s.stateFile())
	if err != nil {
		return nil, err
	}
	root, _ := o["root"].(map[string]any)
	devices, _ := root["named_devices"].([]any) // (an empty list is written as "")
	for _, d := range devices {
		names = append(names, or(text(d, "name"), "unnamed"))
	}
	older, _ := root["devices"].([]any)
	for _, d := range older {
		d, _ := d.(map[string]any)
		certs, _ := d["certs"].([]any)
		for range certs {
			names = append(names, "unnamed")
		}
	}
	return names, nil
}

// text is an object's text at key, safe to print.
func text(object any, key string) string {
	o, _ := object.(map[string]any)
	s, _ := o[key].(string)
	return discover.Clean(s)
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---------- Sunshine's web API ----------

// Error is why pairing can't go on. Log is what Beam's log says instead, when the message
// quotes what Sunshine said.
type Error struct{ Message, Log string }

func (e *Error) Error() string { return e.Message }

// Logged is what the log says of an error: never what Sunshine itself said.
func Logged(err error) string {
	if e := (*Error)(nil); errors.As(err, &e) && e.Log != "" {
		return e.Log
	}
	return err.Error()
}

func failf(format string, a ...any) error { return &Error{Message: fmt.Sprintf(format, a...)} }

var (
	errNoLogin  = failf("Sunshine has no login yet")
	errBadLogin = failf("Sunshine turned down that username and password")
)

// api is Sunshine's web API at https://127.0.0.1:<port>.
type api struct {
	port           int
	cert           string // Sunshine's own certificate's file
	user, password string
}

// client's certificate check is Beam's own: Sunshine signs its own certificate, so the usual
// checks can't pass. It's compared with the one in Sunshine's folder as the connection is made,
// before anything is sent, so another program on the port can't pass for Sunshine. No proxy,
// and no redirect followed: what's sent stays on this computer.
func (a *api) client(limit time.Duration) *http.Client {
	return &http.Client{
		Timeout:       limit,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:       netdial.Dialer{}.DialContext,
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, VerifyPeerCertificate: a.isSunshine},
		},
	}
}

func (a *api) isSunshine(certs [][]byte, _ [][]*x509.Certificate) error {
	data, _ := os.ReadFile(a.cert)
	own, _ := pem.Decode(data)
	if own == nil {
		return failf("can't read Sunshine's certificate (%s), to check it's Sunshine answering on port %d; "+
			"is Sunshine set up with another config folder?", a.cert, a.port)
	}
	if len(certs) == 0 || !bytes.Equal(certs[0], own.Bytes) {
		return failf("what answers on port %d isn't this Sunshine (its certificate isn't %s), so Rimokon sends it nothing",
			a.port, a.cert)
	}
	return nil
}

// call is a call's status, 200 or 404, and the JSON object it answers.
func (a *api) call(ctx context.Context, method, path string, body any, limit time.Duration) (int, map[string]any, error) {
	var send io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		send = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method,
		"https://"+net.JoinHostPort(localhost, strconv.Itoa(a.port))+path, send)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.user != "" {
		req.SetBasicAuth(a.user, a.password)
	}
	resp, err := a.client(limit).Do(req)
	var raw []byte
	if err == nil {
		defer resp.Body.Close()
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}
	if err != nil {
		return 0, nil, a.why(ctx, err)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	switch code := resp.StatusCode; code {
	case http.StatusOK, http.StatusNotFound:
		return code, out, nil
	case http.StatusUnauthorized:
		return 0, nil, errBadLogin
	case http.StatusForbidden:
		return 0, nil, failf("Sunshine refused this computer's own address (see origin_web_ui_allowed in sunshine.conf)")
	default:
		if code/100 == 3 && strings.Contains(resp.Header.Get("Location"), "welcome") {
			return 0, nil, errNoLogin
		}
		e := &Error{Log: fmt.Sprintf("Sunshine answered %d", code)}
		e.Message = e.Log
		if why := []rune(text(out, "error")); len(why) > 0 {
			e.Message += ": " + string(why[:min(len(why), 200)])
		}
		return 0, nil, e
	}
}

// why is a call that failed, in words.
func (a *api) why(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if own := (*Error)(nil); errors.As(err, &own) {
		return own
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return failf("Sunshine isn't running on this machine (nothing on port %d)", a.port)
	}
	if t := net.Error(nil); errors.As(err, &t) && t.Timeout() {
		return failf("Sunshine didn't answer in time")
	}
	if u := (*url.Error)(nil); errors.As(err, &u) {
		err = u.Err
	}
	e := &Error{Log: fmt.Sprintf("couldn't talk to Sunshine on port %d", a.port)}
	e.Message = e.Log + ": " + discover.Clean(err.Error()) // which may quote what answered
	return e
}

// signedIn checks the login: nil when Sunshine takes it, or needs none.
func (a *api) signedIn(ctx context.Context) error {
	_, _, err := a.call(ctx, "GET", "/api/clients/list", nil, apiLimit)
	return err
}

type pairing struct{ id, name, address string }

// waiting are the pairings that wait for a PIN. Sunshine lists them from 2026.9: listed is
// false for an older one, which takes the PIN for the one that waits.
func (a *api) waiting(ctx context.Context) (pairings []pairing, listed bool, err error) {
	code, out, err := a.call(ctx, "GET", "/api/pin", nil, apiLimit)
	if err != nil || code == http.StatusNotFound {
		return nil, false, err
	}
	list, _ := out["pairings"].([]any)
	for _, p := range list {
		if o, ok := p.(map[string]any); ok {
			id, _ := o["id"].(string)
			pairings = append(pairings, pairing{id, text(p, "name"), strings.TrimPrefix(text(p, "address"), "::ffff:")})
		}
	}
	return pairings, true, nil
}

// pin gives Sunshine the PIN that Moonlight shows: whether the pairing is done.
func (a *api) pin(ctx context.Context, pin, name, id string) (bool, error) {
	body := map[string]string{"pin": pin, "name": name}
	if id != "" {
		body["pairing_id"] = id
	}
	_, out, err := a.call(ctx, "POST", "/api/pin", body, pinLimit)
	return saidYes(out), err
}

// createLogin makes Sunshine's first login: without one, it takes this from anybody.
func (a *api) createLogin(ctx context.Context, user, password string) (bool, error) {
	_, out, err := a.call(ctx, "POST", "/api/password",
		map[string]string{"newUsername": user, "newPassword": password, "confirmNewPassword": password}, apiLimit)
	return saidYes(out), err
}

// saidYes is a reply's status: true, or the text "true" that Sunshine 0.23 and before wrote.
func saidYes(reply map[string]any) bool {
	if s, ok := reply["status"].(string); ok {
		return strings.EqualFold(s, "true")
	}
	return reply["status"] == true
}
