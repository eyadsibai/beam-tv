package samsung

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// The TV's REST API: what it is (port 8001, no pairing), and an app's status and launch
// (port 8002, HTTPS with the TV's self-signed certificate).

// restWait is how long an app's REST request may take, as samsungtv's connection timeout.
const restWait = 10 * time.Second

// maxBody is the most of a REST answer read: far more than a TV sends.
const maxBody = 4 << 20

// tlsConfig is the TV's TLS: no certificate check (it's self-signed), and otherwise Go's
// defaults: TLS 1.2 at least, forward-secret suites only, as Python's ssl took for
// samsungtvws and urllib, so every Samsung that worked before does. (Not ws.TLSConfig: the
// RSA key exchange it adds is for old LG TVs.)
func tlsConfig(host string) *tls.Config {
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} //nolint:gosec // TVs' certificates are self-signed
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	return cfg
}

// client is a fresh HTTP client for one request to the TV: never through a proxy (the TV
// is on the local network), no connection kept for later.
func client(host string, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true,
		TLSClientConfig: tlsConfig(host), DialContext: netdial.Dialer{Timeout: timeout}.DialContext}}
}

// info is the TV's REST device info: its "device" (empty when there's none), and whether
// it sent one, a device description.
type info struct {
	dev       *jsonv.Object
	described bool
}

// deviceInfo asks the TV what it is: false when it doesn't answer with a JSON object in
// time (a TV that's off, or something else at the address).
func (d *Driver) deviceInfo(ctx context.Context, host string, wait time.Duration) (info, bool) {
	return d.readDeviceInfo(ctx, host, wait, client(host, wait))
}

func (d *Driver) readDeviceInfo(ctx context.Context, host string, wait time.Duration, httpClient *http.Client) (info, bool) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	u := "http://" + net.JoinHostPort(host, d.infoPort) + "/api/v2/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return info{}, false
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return info{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return info{}, false
	}
	v, err := jsonv.Load(body)
	o, isObject := v.(*jsonv.Object)
	if err != nil || !isObject {
		return info{}, false
	}
	if dev, ok := o.Get("device").(*jsonv.Object); ok {
		return info{dev: dev, described: true}, true
	}
	return info{dev: jsonv.NewObject()}, true
}

// What samsungtvws said of a REST request that failed: the words samsungtv printed.
const (
	restUnreachable = "TV unreachable or feature not supported on this model."
	restNotJSON     = "Failed to parse response from TV. Maybe feature not supported on this model"
)

// appRequest is GET (the app's status) or POST (open it) on /api/v2/applications/<id>,
// and the TV's JSON answer, whatever its HTTP status (a 404 is the TV saying it hasn't the
// app). Its errors say what samsungtv said: the TV unreachable (no connection, or one
// lost), a read that timed out, an answer that isn't JSON.
func (d *Driver) appRequest(ctx context.Context, method, host, id string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, restWait)
	defer cancel()
	u := url.URL{Scheme: "https", Host: net.JoinHostPort(host, d.tlsPort), Path: "/api/v2/applications/" + id}
	connected := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = true }})
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, errors.New(restUnreachable)
	}
	resp, err := client(host, restWait).Do(req)
	var body []byte
	if err == nil {
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
	}
	if err != nil {
		if connected && (ws.IsTimeout(err) || errors.Is(err, context.DeadlineExceeded)) {
			// requests' ReadTimeout, which samsungtvws let through as it was
			return nil, fmt.Errorf("HTTPSConnectionPool(host=%s, port=%s): Read timed out. (read timeout=%d)",
				textfmt.Repr(host), d.tlsPort, int(restWait/time.Second))
		}
		return nil, errors.New(restUnreachable)
	}
	v, err := jsonv.Load(body)
	if err != nil {
		return nil, errors.New(restNotJSON)
	}
	return v, nil
}

// notFound says whether an app request's answer is the TV's 404: {"code": 404, ...} or
// {"status": 404, ...}.
func notFound(v any) bool {
	o, ok := v.(*jsonv.Object)
	if !ok {
		return false
	}
	for _, k := range []string{"code", "status"} {
		if n, ok := o.Get(k).(jsonv.Number); ok && n.Float() == 404 {
			return true
		}
	}
	return false
}

// installed says whether the TV says it has the app: it answers the app's status with
// "running" or "visible", or with its id.
func (d *Driver) installed(ctx context.Context, host, id string) bool {
	v, err := d.appRequest(ctx, http.MethodGet, host, id)
	o, ok := v.(*jsonv.Object)
	if err != nil || !ok {
		return false
	}
	return o.Has("running") || o.Has("visible") || o.Get("id") == id
}

// ---------- the token and the folder it's in ----------

// tokenFile is the pairing token to use: the TV's own (keys/<tv>.samsung-token), or for a
// SAMSUNGTV_HOST at another address a file of that address's own, so pairing with it
// never overwrites the configured TV's. A TV paired through SAMSUNGTV_HOST and set up
// since keeps that pairing: its token moves (not copies, so a later pairing that removes
// the token can't find the old one to bring back).
func (d *Driver) tokenFile() (string, error) {
	main, own := d.mainToken(), overrideToken
	if d.elsewhere() {
		return own(override()), nil
	}
	if d.host != "" {
		if _, err := os.Stat(main); errors.Is(err, os.ErrNotExist) {
			if data, err := os.ReadFile(own(d.host)); err == nil {
				kept, err := d.keep(main, func() error { return config.WritePrivate(main, data) })
				if err != nil {
					return "", fmt.Errorf("can't move the pairing token: %s", osText(err))
				}
				if kept {
					os.Remove(own(d.host))
				}
			}
		}
	}
	return main, nil
}

// overrideToken is the token file of the TV at addr, as SAMSUNGTV_HOST named it.
func overrideToken(addr string) string {
	return filepath.Join(config.KeysDir(), "override-"+addrSlug(addr)+".token")
}

// tokenKey is what the file of a TV's token is called.
const tokenKey = "token"

// mainToken is the TV's own token file (keys/<tv>.samsung-token).
func (d *Driver) mainToken() string { return pair.Path("samsung", d.name, tokenKey) }

// addrSlug is an address as part of a file name: anything but letters, digits, dots and
// dashes made _, no dots at the ends.
func addrSlug(addr string) string {
	b := []byte(addr)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	s := string(b)
	for len(s) > 0 && s[0] == '.' {
		s = s[1:]
	}
	for len(s) > 0 && s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	if s == "" {
		return "_"
	}
	return s
}

// tighten fixes the modes of the keys folder and the TV's token, as saved by older
// versions with the default umask: the folder 0700, the token 0600. It's also where every
// command starts, so it notes the TV's tokens, which must never be said or logged: even a
// command that sends none may hear one back from the TV.
func (d *Driver) tighten() {
	dir := config.KeysDir()
	if st, err := os.Stat(dir); err == nil && st.IsDir() && st.Mode().Perm()&0o077 != 0 {
		os.Chmod(dir, 0o700)
	}
	if st, err := os.Stat(d.mainToken()); err == nil && st.Mode().Perm()&0o077 != 0 {
		os.Chmod(d.mainToken(), 0o600)
	}
	for _, f := range []string{d.mainToken(), overrideToken(d.host), overrideToken(override())} {
		if t, ok := pair.Load(f); ok {
			rimokonlog.NoteSecret(t)
		}
	}
}

// osText is an OS error as Python prints it ("[Errno 13] Permission denied"), without the
// path Go's own message would name.
func osText(err error) string {
	if s, ok := textfmt.OSError(err); ok {
		return s
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// Identity is the MAC address the TV at the address set up gives in its device info, as
// remember saves it (device.Identifier).
func (d *Driver) Identity(ctx context.Context) string {
	if d.host == "" {
		return ""
	}
	in, ok := d.deviceInfo(ctx, d.host, 2*time.Second)
	if !ok {
		return ""
	}
	mac, _ := in.dev.Get("wifiMac").(string)
	return mac
}
