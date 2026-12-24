package lg

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

const notifyPowerURI = "ssap://com.webos.service.tvpower/power/getPowerState"
const notifyToastURI = "ssap://system.notifications/createToast"

// Verify the entire private SSAP transaction, including malformed responses the
// real-device simulator doesn't normally emit.
func TestNotifyRefusesKnownOffAndRequiresAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		power     map[string]any
		ack       map[string]any
		kind      error
		wantToast bool
	}{
		{"power missing", map[string]any{"returnValue": true}, map[string]any{"returnValue": true}, nil, true},
		{"power not a string", map[string]any{"returnValue": true, "state": []string{"Active"}}, map[string]any{"returnValue": true}, nil, true},
		{"power unknown", map[string]any{"returnValue": true, "state": "unknown"}, map[string]any{"returnValue": true}, nil, true},
		{"power 401", map[string]any{"returnValue": false, "errorText": "401 denied"}, map[string]any{"returnValue": true}, nil, true},
		{"power 404", map[string]any{"returnValue": false, "errorText": "404 unavailable"}, map[string]any{"returnValue": true}, nil, true},
		{"power silence", nil, map[string]any{"returnValue": true}, nil, true},
		{"standby", map[string]any{"returnValue": true, "state": "Active Standby"}, nil, device.ErrOff, false},
		{"suspended", map[string]any{"returnValue": true, "state": "Suspend"}, nil, device.ErrOff, false},
		{"picture off", map[string]any{"returnValue": true, "state": "Screen Off"}, nil, device.ErrOff, false},
		{"ack missing", map[string]any{"returnValue": true, "state": "Active"}, map[string]any{}, device.ErrBadReply, true},
		{"refusal", map[string]any{"returnValue": true, "state": "Active"}, map[string]any{"returnValue": false, "errorText": "private notification text"}, device.ErrRefused, true},
		{"ack", map[string]any{"returnValue": true, "state": "Active"}, map[string]any{"returnValue": true}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("LGTV_HOST", "")
			var saw []string
			srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				var req struct {
					Type, ID, URI string
					Payload       map[string]any
				}
				if json.Unmarshal([]byte(text), &req) != nil {
					return
				}
				reply := map[string]any{"type": "response", "id": req.ID}
				switch {
				case req.Type == "register":
					reply["type"] = "registered"
					reply["payload"] = map[string]any{"client-key": "k"}
				case req.URI == notifyPowerURI:
					if tc.power == nil {
						return
					}
					reply["payload"] = tc.power
				case req.URI == notifyToastURI:
					reply["payload"] = tc.ack
				default:
					reply["type"] = "error"
				}
				data, _ := json.Marshal(reply)
				c.Text(string(data))
			})
			host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			conf := tvConf{name: "living", host: host}
			freshKey(t, conf, time.Now())
			d := &Driver{conf: conf, port: port}
			err = d.NotifyDirect(t.Context(), "private notification text")
			if !errors.Is(err, tc.kind) {
				t.Fatalf("notification err = %v, want kind %v", err, tc.kind)
			}
			if err != nil && strings.Contains(err.Error(), "private notification text") {
				t.Error("device echoed private notification text")
			}
			for _, text := range srv.Messages() {
				var req struct{ Type, URI string }
				if err := json.Unmarshal([]byte(text), &req); err != nil {
					t.Fatal(err)
				}
				if req.Type == "register" {
					saw = append(saw, "register")
				} else {
					saw = append(saw, req.URI)
				}
			}
			want := []string{"register", notifyPowerURI}
			if tc.wantToast {
				want = append(want, notifyToastURI)
			}
			if !slices.Equal(saw, want) {
				t.Errorf("requests = %v, want %v", saw, want)
			}
		})
	}
}

// A malformed saved hostname must never be reinterpreted as a URL with
// userinfo and a different actual host.
func TestNotifyAndInventoryDoNotReinterpretConfiguredHost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "")
	srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
		var req struct{ ID string }
		json.Unmarshal([]byte(text), &req)
		data, _ := json.Marshal(map[string]any{"type": "registered", "id": req.ID, "payload": map[string]any{"client-key": "k"}})
		c.Text(string(data))
	})
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	conf := tvConf{name: "living", host: "user@" + host}
	freshKey(t, conf, time.Now())
	d := &Driver{conf: conf, port: port}
	err = d.NotifyDirect(t.Context(), "hello")
	if !errors.Is(err, device.ErrCantDo) || len(srv.Messages()) != 0 {
		t.Fatal("an invalid configured host was reinterpreted as a notification endpoint")
	}
	d.inventoryPeek(t.Context())
	if len(srv.Messages()) != 0 {
		t.Fatal("inventory sent a saved key to a reinterpreted hostname")
	}
}

// Notification authentication must use the saved key and never accept or
// write a replacement from even a syntactically registered reply.
func TestNotifyRejectsAReplacementRegistrationKey(t *testing.T) {
	for _, replacement := range []string{"", "different-fixture-key"} {
		t.Run(replacement, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("LGTV_HOST", "")
			srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				var req struct{ Type, ID, URI string }
				if json.Unmarshal([]byte(text), &req) != nil {
					return
				}
				reply := map[string]any{"type": "response", "id": req.ID, "payload": map[string]any{"returnValue": true, "state": "Active"}}
				if req.Type == "register" {
					reply["type"] = "registered"
					reply["payload"] = map[string]any{"client-key": replacement}
				}
				data, _ := json.Marshal(reply)
				c.Text(string(data))
			})
			host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			conf := tvConf{name: "living", host: host}
			freshKey(t, conf, time.Now())
			d := &Driver{conf: conf, port: port}
			err = d.NotifyDirect(t.Context(), "hello")
			keyfile, _ := conf.keyFile()
			saved, readErr := os.ReadFile(keyfile)
			if !errors.Is(err, device.ErrNotPaired) || len(srv.Messages()) != 1 ||
				readErr != nil || string(saved) != "k" {
				t.Fatal("notification accepted or saved a replacement key")
			}
		})
	}
}

// No registration reply says nothing about whether the TV retains our key.
func TestNotifyDistinguishesKeyRefusalFromMissingReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		close       bool
		kind        error
	}{
		{"silence", "", false, device.ErrNoAnswer},
		{"disconnect", "", true, device.ErrNoAnswer},
		{"unrelated", `{"type":"registered","id":"elsewhere","payload":{"client-key":"k"}}`, false, device.ErrBadReply},
		{"unclear", `{"type":"response","id":"register","payload":{"returnValue":true}}`, false, device.ErrBadReply},
		{"prompt", `{"type":"response","id":"register","payload":{"pairingType":"PROMPT"}}`, false, device.ErrNotPaired},
		{"refused", `{"type":"error","id":"register","error":"401 denied"}`, false, device.ErrNotPaired},
		{"forbidden", `{"type":"error","id":"register","error":"403 denied"}`, false, device.ErrNotPaired},
		{"application error", `{"type":"error","id":"register","error":"500 Application error"}`, false, device.ErrRefused},
		{"error with forbidden code", `{"type":"error","id":"register","error":"denied","payload":{"errorCode":403}}`, false, device.ErrNotPaired},
		{"response with unauthorized code", `{"type":"response","id":"register","payload":{"returnValue":false,"errorCode":401}}`, false, device.ErrNotPaired},
		{"response with application error", `{"type":"response","id":"register","payload":{"returnValue":false,"errorCode":500}}`, false, device.ErrRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("LGTV_HOST", "")
			srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				if tc.close {
					c.Frame(wstest.OpClose, true, nil)
				} else if tc.reply != "" {
					c.Text(tc.reply)
				}
			})
			host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			conf := tvConf{name: "living", host: host}
			freshKey(t, conf, time.Now())
			d := &Driver{conf: conf, port: port}
			err = d.NotifyDirect(t.Context(), "hello")
			if !errors.Is(err, tc.kind) || strings.Contains(err.Error(), "pair it first") != (tc.kind == device.ErrNotPaired) {
				t.Errorf("notification error = %v, want %v", err, tc.kind)
			}
			if len(srv.Messages()) != 1 {
				t.Error("continued after registration failed")
			}
		})
	}
}

// Ordinary argv notifications use the existing host resolution, including a
// saved receiver's confirmed new address and the explicit host's own key.
func TestNotifyArgvFollowsResolvedHost(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
	}{{"moved", false}, {"override", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ownConfig(t)
			t.Setenv("LGTV_HOST", "")
			srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				var req struct{ Type, ID, URI string }
				if json.Unmarshal([]byte(text), &req) != nil {
					return
				}
				reply := map[string]any{"type": "response", "id": req.ID, "payload": map[string]any{"returnValue": true, "state": "Active"}}
				if req.Type == "register" {
					reply["type"] = "registered"
					reply["payload"] = map[string]any{"client-key": "k"}
				}
				data, _ := json.Marshal(reply)
				c.Text(string(data))
			})
			host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			conf := tvConf{name: "living", host: "192.0.2.9", mac: "aa:bb:cc:dd:ee:ff"}
			asked := network(t, host, map[string]string{host: conf.mac})
			if tc.explicit {
				t.Setenv("LGTV_HOST", host)
			}
			freshKey(t, conf, time.Now())
			d := &Driver{conf: conf, port: port}
			if err := d.Notify(t.Context(), "hello"); err != nil {
				t.Fatalf("ordinary notification did not use the resolved host: %v", err)
			}
			if len(srv.Messages()) != 3 || (len(*asked) != 0) == tc.explicit {
				t.Errorf("requests %d, lookups %v", len(srv.Messages()), *asked)
			}
		})
	}
}

func TestNotifyArgvCancelledDoesNotResolveHost(t *testing.T) {
	ownConfig(t)
	t.Setenv("LGTV_HOST", "")
	asked := network(t, "", nil)
	knocks := 0
	knock = func(string) bool { knocks++; return false }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := &Driver{conf: tvConf{name: "living", host: "192.0.2.9"}, port: "3001"}
	if err := d.Notify(ctx, "hello"); !errors.Is(err, context.Canceled) || knocks != 0 || len(*asked) != 0 {
		t.Errorf("cancelled notification resolved a host or lost cancellation: %v, %d knocks, %v", err, knocks, *asked)
	}
}

// A connection lost once the message is sent isn't a TV that couldn't be reached: it may have
// shown the message.
func TestNotifyConnectionLostAfterSending(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "")
	srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
		var req struct{ Type, ID, URI string }
		if json.Unmarshal([]byte(text), &req) != nil {
			return
		}
		if req.URI == notifyToastURI {
			c.Frame(wstest.OpClose, true, nil)
			return
		}
		reply := map[string]any{"type": "response", "id": req.ID, "payload": map[string]any{"returnValue": true, "state": "Active"}}
		if req.Type == "register" {
			reply["type"], reply["payload"] = "registered", map[string]any{"client-key": "k"}
		}
		data, _ := json.Marshal(reply)
		c.Text(string(data))
	})
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	conf := tvConf{name: "living", host: host}
	freshKey(t, conf, time.Now())
	err = (&Driver{conf: conf, port: port}).NotifyDirect(t.Context(), "hello")
	var e *device.Error
	if !errors.As(err, &e) || e.Kind != device.ErrNoAnswer {
		t.Errorf("%v (%#v)", err, err)
	}
}
