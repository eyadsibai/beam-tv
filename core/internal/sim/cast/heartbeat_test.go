//go:build linux || darwin

package cast_test

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

// Unlike the fresh-connection heartbeat in TestParity_Cast, this sender
// identifies itself before waiting for an unsolicited PING. The command replay
// filters incidental heartbeats, so read the next frame without that filter.
func TestCastHeartbeatTargetsIdentifiedSender(t *testing.T) {
	host := contract.Loopback(t, cast.CastPort, cast.HTTPPort, cast.HTTPSPort)
	sim, err := cast.Start(cast.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	client, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp",
		net.JoinHostPort(host, strconv.Itoa(cast.CastPort)), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	const sender = "sender-learned"
	const requestID = 42
	frame, err := (castv2.Message{Source: sender, Dest: castv2.Platform, Namespace: castv2.NSReceiver,
		Payload: `{"type":"GET_STATUS","requestId":42}`}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := client.Write(frame); err != nil || n != len(frame) {
		t.Fatalf("write receiver request: %d/%d, %v", n, len(frame), err)
	}
	if err := client.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for {
		reply, err := castv2.ReadFrame(client)
		if err != nil {
			t.Fatalf("read receiver reply: %v", err)
		}
		// The five-second ticker might have fired before the command was
		// processed. Only the matching command reply proves the new identity.
		if unsolicitedPing(sender, reply) {
			continue
		}
		var status struct {
			Type      string `json:"type"`
			RequestID int    `json:"requestId"`
		}
		err = json.Unmarshal([]byte(reply.Payload), &status)
		if err != nil || reply.Source != castv2.Platform || reply.Dest != sender || reply.Namespace != castv2.NSReceiver ||
			reply.Version != 0 || reply.PayloadType != castv2.String || status.Type != "RECEIVER_STATUS" || status.RequestID != requestID {
			t.Fatalf("expected receiver reply addressed to %q for request %d, got %+v (%v)", sender, requestID, reply, err)
		}
		break
	}

	if err := client.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ping, err := castv2.ReadFrame(client)
	if err != nil {
		t.Fatalf("read heartbeat after sender identification: %v", err)
	}
	if ping.Source != castv2.Platform || ping.Dest != sender || ping.Namespace != castv2.NSHeartbeat ||
		ping.Version != 0 || ping.PayloadType != castv2.String || ping.Payload != `{"type":"PING"}` {
		t.Fatalf("expected unsolicited PING addressed to %q, got %+v", sender, ping)
	}
}
