package lg

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// The reply's ID is the only identifier a timer may close. A malformed
// reply must not cause a close request or send any other action.
func TestAlertChecksReplyIDAndSendsOnlyOwnClose(t *testing.T) {
	for _, tc := range []struct {
		name      string
		id        any
		wantClose bool
	}{
		{"normal", "com.webos.service.apiadapter-7", true},
		{"missing", nil, false}, {"empty", "", false}, {"numeric", 7, false},
		{"control", "bad\nidentifier", false},
		{"oversized", strings.Repeat("x", 513), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("LGTV_HOST", "")
			srv := wstest.NewTLS(t, func(c *wstest.Conn, text string) {
				var req struct{ Type, ID, URI string }
				if json.Unmarshal([]byte(text), &req) != nil {
					return
				}
				reply := map[string]any{"type": "response", "id": req.ID}
				switch {
				case req.Type == "register":
					reply["type"] = "registered"
					reply["payload"] = map[string]any{"client-key": "k"}
				case req.URI == notifyPowerURI:
					reply["payload"] = map[string]any{"returnValue": true, "state": "Active"}
				case req.URI == "ssap://system.notifications/createAlert":
					reply["payload"] = map[string]any{"returnValue": true, "alertId": tc.id}
				case req.URI == "ssap://system.notifications/closeAlert":
					reply["payload"] = map[string]any{"returnValue": true}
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
			err = d.Alert(t.Context(), "Private title", "Private message", "OK", time.Millisecond)
			if tc.wantClose && err != nil || !tc.wantClose && !errors.Is(err, device.ErrBadReply) {
				t.Errorf("unexpected alert result: %v", err)
			}
			n := 3
			if tc.wantClose {
				n++
			}
			got := srv.Messages()
			if len(got) != n {
				t.Fatalf("sent %d requests, expected %d", len(got), n)
			}
			var creation struct {
				URI     string
				Payload map[string]any
			}
			if err := json.Unmarshal([]byte(got[2]), &creation); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"title": "Private title", "message": "Private message", "buttons": []any{map[string]any{"label": "OK"}}}
			expectedBytes, _ := json.Marshal(want)
			actualBytes, _ := json.Marshal(creation.Payload)
			if creation.URI != "ssap://system.notifications/createAlert" || string(expectedBytes) != string(actualBytes) {
				t.Error("create payload contains extra or missing fields")
			}
			if tc.wantClose {
				var close struct {
					URI     string
					Payload map[string]any
				}
				if err := json.Unmarshal([]byte(got[3]), &close); err != nil {
					t.Fatal(err)
				}
				if close.URI != "ssap://system.notifications/closeAlert" || len(close.Payload) != 1 || close.Payload["alertId"] != tc.id {
					t.Error("timer did not close its exact own ID")
				}
			}
		})
	}
}

func TestAlertValidatesTextBeforeOpeningPairing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LGTV_HOST", "")
	d := &Driver{conf: tvConf{name: "living", host: "127.0.0.1"}, port: "1"}
	for _, tc := range []struct{ title, message, label string }{
		{"", "bad\u202e text", "OK"},
		{"bad\n title", "message", "OK"},
		{"", strings.Repeat("x", 161), "OK"},
		{"", " ", "OK"},
		{"", "message", "Run"},
	} {
		err := d.Alert(t.Context(), tc.title, tc.message, tc.label, 0)
		if !errors.Is(err, device.ErrCantDo) {
			t.Errorf("invalid alert reached pairing lookup: %v", err)
		}
	}
}
