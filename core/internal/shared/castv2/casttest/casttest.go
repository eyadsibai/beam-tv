// Package casttest is a Google Cast device for tests, in process: a TLS listener on
// 127.0.0.1 (with a certificate made here) that answers the connection, heartbeat,
// receiver, media and YouTube MDX namespaces the way tests/sim/cast_sim.py does, and
// records what it's sent. Point castv2.CastPort at Port.
package casttest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
)

// Apps are the apps the device knows: id -> name and namespaces.
var Apps = map[string]struct {
	Name       string
	Namespaces []string
}{
	castv2.MediaReceiver: {"Default Media Receiver", []string{castv2.NSMedia}},
	castv2.YouTubeApp:    {"YouTube", []string{castv2.NSMedia, castv2.NSMDX}},
	castv2.Backdrop:      {"Backdrop", nil},
}

// Got is one message the device received: its namespace, type and destination.
type Got struct{ NS, Type, Dest string }

// Device is the fake device. Lock Mu to change its fields while it runs.
type Device struct {
	Port int

	Mu        sync.Mutex
	Level     float64
	Muted     bool
	App       string // the app on it, "" for none
	Transport string // the app's transport
	Session   int    // the media session, 0 for none
	State     string // its player state
	Silent    bool   // take messages, answer nothing
	NoMDX     bool   // the YouTube app never says its screen id
	NoPong    bool   // PINGs go unanswered
	Refuse    bool   // the media app refuses PLAY, PAUSE and STOP (INVALID_PLAYER_STATE)
	// Receiver requests refused, by type (LAUNCH, GET_STATUS, ...), with the reason given
	Deny    map[string]string
	Got     []Got
	Screens int // screen ids handed out
	Conns   int // connections open now

	ln    net.Listener
	next  int
	conns map[net.Conn]*conn
}

// New starts a device on 127.0.0.1, idle at volume 30; it stops when the test ends.
func New(t testing.TB) *Device {
	t.Helper()
	cert := certificate(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	d := &Device{Port: ln.Addr().(*net.TCPAddr).Port, Level: 0.3, ln: ln, next: 1, conns: map[net.Conn]*conn{}}
	go d.accept()
	t.Cleanup(d.Close)
	return d
}

// certificate is a self-signed one for 127.0.0.1, made now.
func certificate(t testing.TB) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Cast test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// Close stops listening and drops every connection.
func (d *Device) Close() {
	d.ln.Close()
	d.Mu.Lock()
	defer d.Mu.Unlock()
	for c := range d.conns {
		c.Close()
	}
}

// Launch puts app on the device now, as if another sender had (its media idle).
func (d *Device) Launch(app string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	d.launch(app)
}

func (d *Device) launch(app string) {
	d.App, d.Transport, d.Session, d.State = app, fmt.Sprintf("web-%d", d.next), 0, ""
	d.next++
}

// Play starts a media session in the Default Media Receiver now, in state (PLAYING, PAUSED).
func (d *Device) Play(state string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	if d.App != castv2.MediaReceiver {
		d.launch(castv2.MediaReceiver)
	}
	d.Session, d.State = d.next, state
	d.next++
}

// Ping sends a PING to every sender connected, as a device does now and then.
func (d *Device) Ping() {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	for _, c := range d.conns {
		go c.send(castv2.Platform, castv2.NSHeartbeat, map[string]any{"type": "PING"})
	}
}

// Raw writes data as it is to every sender connected: a frame of the test's own making.
func (d *Device) Raw(data []byte) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	for _, c := range d.conns {
		c.mu.Lock()
		c.Write(data)
		c.mu.Unlock()
	}
}

// Types are the types of the messages received in namespace ns, in order (heartbeats
// included).
func (d *Device) Types(ns string) []string {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	var out []string
	for _, g := range d.Got {
		if g.NS == ns {
			out = append(out, g.Type)
		}
	}
	return out
}

// Open is how many connections are open now.
func (d *Device) Open() int {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.Conns
}

// short is a namespace as Got has it: without Cast's own prefix.
func short(ns string) string { return strings.TrimPrefix(ns, "urn:x-cast:com.google.cast.") }

// Received is every message received but the heartbeats.
func (d *Device) Received() []Got {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	var out []Got
	for _, g := range d.Got {
		if g.NS != short(castv2.NSHeartbeat) {
			out = append(out, g)
		}
	}
	return out
}

func (d *Device) accept() {
	for {
		c, err := d.ln.Accept()
		if err != nil {
			return
		}
		cc := &conn{Conn: c}
		d.Mu.Lock()
		d.conns[c] = cc
		d.Conns++
		d.Mu.Unlock()
		go d.serve(cc)
	}
}

type conn struct {
	net.Conn
	mu sync.Mutex
}

func (c *conn) send(source, ns string, payload map[string]any) {
	text, _ := json.Marshal(payload)
	frame, _ := castv2.Message{Source: source, Dest: castv2.Sender, Namespace: ns, Payload: string(text)}.Frame()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Write(frame)
}

func (d *Device) serve(c *conn) {
	raw := c.Conn
	defer func() {
		raw.Close()
		d.Mu.Lock()
		delete(d.conns, raw)
		d.Conns--
		d.Mu.Unlock()
	}()
	for {
		m, err := castv2.ReadFrame(raw)
		if err != nil {
			return
		}
		var p map[string]any
		json.Unmarshal([]byte(m.Payload), &p)
		typ, _ := p["type"].(string)
		rid, _ := p["requestId"].(float64)
		d.Mu.Lock()
		d.Got = append(d.Got, Got{short(m.Namespace), typ, m.Dest})
		silent := d.Silent
		d.Mu.Unlock()
		if !silent {
			d.handle(c, m, typ, int(rid), p)
		}
	}
}

// receiverStatus is the device's RECEIVER_STATUS; lock Mu.
func (d *Device) receiverStatus(rid int) map[string]any {
	st := map[string]any{"volume": map[string]any{"level": d.Level, "muted": d.Muted, "controlType": "attenuation"}}
	if d.App != "" {
		a := Apps[d.App]
		var nss []any
		for _, n := range a.Namespaces {
			nss = append(nss, map[string]any{"name": n})
		}
		st["applications"] = []any{map[string]any{"appId": d.App, "displayName": a.Name, "namespaces": nss,
			"sessionId": "s-" + d.Transport, "transportId": d.Transport, "statusText": a.Name}}
	}
	return map[string]any{"type": "RECEIVER_STATUS", "requestId": rid, "status": st}
}

// mediaStatus is the app's MEDIA_STATUS; lock Mu.
func (d *Device) mediaStatus(rid int) map[string]any {
	var list []any
	if d.Session != 0 {
		list = append(list, map[string]any{"mediaSessionId": d.Session, "playerState": d.State, "currentTime": 1.5,
			"media": map[string]any{"contentId": "http://192.0.2.5/a.mp4", "duration": 60.0}})
	}
	return map[string]any{"type": "MEDIA_STATUS", "requestId": rid, "status": list}
}

func (d *Device) handle(c *conn, m castv2.Message, typ string, rid int, p map[string]any) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	switch {
	case m.Namespace == castv2.NSHeartbeat:
		if typ == "PING" && !d.NoPong {
			go c.send(m.Dest, castv2.NSHeartbeat, map[string]any{"type": "PONG"})
		}
	case m.Namespace == castv2.NSReceiver && m.Dest == castv2.Platform:
		if reason, ok := d.Deny[typ]; ok {
			kind := "INVALID_REQUEST"
			if typ == "LAUNCH" {
				kind = "LAUNCH_ERROR"
			}
			go c.send(castv2.Platform, castv2.NSReceiver, map[string]any{"type": kind, "requestId": rid, "reason": reason})
			return
		}
		switch typ {
		case "GET_STATUS":
		case "LAUNCH":
			app, _ := p["appId"].(string)
			if _, ok := Apps[app]; !ok {
				go c.send(castv2.Platform, castv2.NSReceiver, map[string]any{"type": "LAUNCH_ERROR", "requestId": rid, "reason": "NOT_FOUND"})
				return
			}
			d.launch(app)
		case "SET_VOLUME":
			v, _ := p["volume"].(map[string]any)
			if l, ok := v["level"].(float64); ok {
				d.Level = l
			}
			if mu, ok := v["muted"].(bool); ok {
				d.Muted = mu
			}
		default:
			go c.send(castv2.Platform, castv2.NSReceiver, map[string]any{"type": "INVALID_REQUEST", "requestId": rid})
			return
		}
		st := d.receiverStatus(rid)
		go c.send(castv2.Platform, castv2.NSReceiver, st)
	case d.App != "" && m.Dest == d.Transport && m.Namespace == castv2.NSMedia:
		tid := d.Transport
		switch typ {
		case "GET_STATUS":
		case "PLAY", "PAUSE", "STOP":
			if d.Refuse {
				go c.send(tid, castv2.NSMedia, map[string]any{"type": "INVALID_PLAYER_STATE", "requestId": rid})
				return
			}
			if id, _ := p["mediaSessionId"].(float64); d.Session == 0 || int(id) != d.Session {
				go c.send(tid, castv2.NSMedia, map[string]any{"type": "INVALID_REQUEST", "requestId": rid, "reason": "INVALID_MEDIA_SESSION_ID"})
				return
			}
			switch typ {
			case "PLAY":
				d.State = "PLAYING"
			case "PAUSE":
				d.State = "PAUSED"
			default:
				d.Session, d.State = 0, ""
			}
		default:
			go c.send(tid, castv2.NSMedia, map[string]any{"type": "INVALID_REQUEST", "requestId": rid})
			return
		}
		st := d.mediaStatus(rid)
		go c.send(tid, castv2.NSMedia, st)
	case d.App == castv2.YouTubeApp && m.Dest == d.Transport && m.Namespace == castv2.NSMDX:
		if typ == "getMdxSessionStatus" && !d.NoMDX {
			d.Screens++
			screen := "test-screen-" + strconv.Itoa(d.Screens)
			go c.send(d.Transport, castv2.NSMDX, map[string]any{"type": "mdxSessionStatus", "data": map[string]any{"screenId": screen}})
		}
	}
}
