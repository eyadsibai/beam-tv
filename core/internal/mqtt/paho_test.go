package mqtt

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
	sim "github.com/eyadsibai/rimokon/core/internal/sim/mqtt"
)

func TestPahoSealedSession(t *testing.T) {
	for _, failure := range []string{"auth", "subscribe", "ok", "TLS"} {
		t.Run(failure, func(t *testing.T) {
			sandbox(t)
			b, err := sim.Start()
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			b.RefuseLogin = failure == "auth"
			b.RefuseSubscribe = failure == "subscribe"
			for _, retain := range []bool{true, false} {
				cmd := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
				cmd.Retain = retain
				cmd.Payload = []byte("ON")
				cmd.TopicName = root + "/test/set"
				b.Send <- cmd
			}
			go b.Serve()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			path := t.TempDir() + "/profile"
			url := "mqtt://" + b.Addr().String()
			local := "true"
			if failure == "TLS" {
				url = "mqtts://" + b.Addr().String()
				local = "false"
			}
			if err := os.WriteFile(path, []byte(`{"broker":"`+url+`","username":"owner","password":"do-not-print","local_plaintext":`+local+`,"export":[]}`), 0600); err != nil {
				t.Fatal(err)
			}
			p, err := Read(path)
			if err != nil {
				t.Fatal(err)
			}
			c, err := Paho{}.Connect(ctx, p, Will{Topic: root + "/trial/available", Payload: "offline", Retained: true})
			if failure == "auth" && (err == nil || !strings.Contains(err.Error(), "broker refused the login")) {
				t.Errorf("bad password gave no reason: %v", err)
			}
			if failure == "auth" || failure == "TLS" {
				if err == nil || strings.Contains(err.Error(), "do-not-print") {
					t.Fatal("unexpected connection or leaked credentials")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			err = c.Subscribe(ctx, []string{root + "/test/set"})
			if failure == "subscribe" {
				if err == nil {
					t.Fatal("ignored SUBACK refusal")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, retain := range []bool{true, false} {
				select {
				case m := <-c.Messages():
					if m.Retained != retain || m.Payload != "ON" || m.At.IsZero() {
						t.Fatal("message provenance lost")
					}
				case <-ctx.Done():
					t.Fatal("no commands")
				}
			}
			if err := c.Publish(ctx, root+"/trial/available", "offline", true); err != nil {
				t.Fatal(err)
			}
			c.Close()
			select {
			case err := <-b.Done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("no disconnect")
			}
		})
	}
}
