//go:build linux || darwin

// Package simkit is what Beam's simulated TVs share: an address of their own, the
// self-signed certificate, the HTTP server and the WebSocket on it, SSDP, Wake-on-LAN, the
// DLNA player, and the /_sim/ endpoints the tests read and steer a simulator through.
// Test-only: nothing shipped uses it.
//
// The simulators were Python first (tests/sim), on aiohttp, and were proven against those:
// what they send is written as Python wrote it (JSON with a space after each comma and
// colon, anything past ASCII escaped), and what aiohttp says for a path or a method nobody
// serves is said the same way.
package simkit

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// emulated is scripts/tv-emulator's own network (RFC 5737's TEST-NET-1: never a real one).
var emulated = net.IPNet{IP: net.IPv4(192, 0, 2, 0), Mask: net.CIDRMask(24, 32)}

// CheckHost is an error when host isn't an address a simulator may serve on: a loopback one,
// or one of scripts/tv-emulator's when network is set. On any other it would be a TV for
// everyone on this machine's network.
func CheckHost(host string, network bool) error {
	ip := net.ParseIP(host)
	if ip.To4() == nil {
		return fmt.Errorf("%q isn't an IPv4 address", host)
	}
	if !ip.IsLoopback() && !(network && emulated.Contains(ip)) {
		return fmt.Errorf("%s isn't a loopback address, or tv-emulator's: the simulator never listens past this machine", host)
	}
	return nil
}

// CheckDemoHost accepts only canonical IPv4 loopback addresses, without DNS
// resolution or the network option used by the separate test emulator.
func CheckDemoHost(host string) error {
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsLoopback() || ip.String() != host {
		return errors.New("a demo simulator must use a numeric IPv4 loopback address")
	}
	return nil
}

// OwnHost finds a simulator an address of its own, where try can have every port it needs: on
// Linux, anywhere in 127.0.0.0/8; elsewhere there's only 127.0.0.1, where try's error is the
// answer. try binds the ports, so nobody can take one between a check and its use.
func OwnHost(try func(host string) error) error {
	if runtime.GOOS != "linux" {
		return try("127.0.0.1")
	}
	var err error
	for range 20 {
		err = try(fmt.Sprintf("127.%d.%d.%d", 64+mrand.IntN(187), mrand.IntN(256), 1+mrand.IntN(254)))
		if !errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
	}
	return err
}

// theKey is the one RSA key of every certificate this process makes: it takes far longer to
// make than the rest of a simulator.
var theKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

// Certificate is a throwaway self-signed one, as TVs serve on the LAN.
func Certificate(commonName string) (tls.Certificate, error) {
	key, err := theKey()
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: commonName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// UUID is uuid.uuid5(uuid.NAMESPACE_URL, name): a TV's, the same every time for its address.
func UUID(name string) string {
	h := sha1.New()
	h.Write([]byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8})
	h.Write([]byte(name))
	u := h.Sum(nil)[:16]
	u[6], u[8] = u[6]&0x0f|0x50, u[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[:4], u[4:6], u[6:8], u[8:10], u[10:])
}

// Seconds is a number of them, as Python writes a float: 1.0, not 1.
type Seconds float64

// MarshalJSON is repr().
func (s Seconds) MarshalJSON() ([]byte, error) { return []byte(py.FloatRepr(float64(s))), nil }

// Duration is as much time.
func (s Seconds) Duration() time.Duration { return time.Duration(float64(s) * float64(time.Second)) }

// Dict is a JSON object with its keys in this order: key, value, key, value, ...
func Dict(kv ...any) *py.Object {
	o := py.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// JSON is v as Python's json.dumps writes it. v is what encoding/json takes, or py.Load gives.
func JSON(v any) string {
	if o, ok := v.(*py.Object); ok {
		return py.Dumps(o, true)
	}
	b, err := json.Marshal(v)
	if err == nil {
		v, err = py.Load(b)
	}
	if err != nil {
		panic(err) // a simulator's own state or reply, which always has a JSON form
	}
	return py.Dumps(v, true)
}

// Changes is what a simulator's Set takes, as /_sim/set would read it: an error, not a panic,
// for a value with no JSON form (NaN, a channel, a function) or more nesting than py.Load
// takes.
func Changes(changes map[string]any) (*py.Object, error) {
	b, err := json.Marshal(changes)
	if err != nil {
		return nil, err
	}
	v, err := py.Load(b)
	if err != nil {
		return nil, err
	}
	return py.AsObject(v), nil
}

// DecodeBase64 is base64.b64decode(s): what isn't in the alphabet is skipped, and so is
// padding with more after it. Missing padding is an error.
func DecodeBase64(s string) ([]byte, bool) {
	var out []byte
	var quad, bits, pads int
	for _, c := range []byte(s) {
		var v int
		switch {
		case c >= 0x80:
			return nil, false // "string argument should contain only ASCII characters"
		case c >= 'A' && c <= 'Z':
			v = int(c - 'A')
		case c >= 'a' && c <= 'z':
			v = int(c-'a') + 26
		case c >= '0' && c <= '9':
			v = int(c-'0') + 52
		case c == '+':
			v = 62
		case c == '/':
			v = 63
		case c == '=':
			pads++
			continue
		default:
			continue
		}
		pads = 0
		bits = bits<<6 | v
		if quad++; quad > 1 {
			out = append(out, byte(bits>>(8-2*quad)))
		}
		if quad == 4 {
			quad, bits = 0, 0
		}
	}
	return out, quad == 0 || quad > 1 && quad+pads >= 4
}
