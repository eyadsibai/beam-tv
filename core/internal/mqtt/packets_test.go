package mqtt

import (
	"context"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

// hostile is a broker on this computer that does what answer says with each packet it gets.
func hostile(t *testing.T, answer func(net.Conn, packets.ControlPacket)) (p Profile, gone chan struct{}) {
	t.Helper()
	sandbox(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone = make(chan struct{})
	t.Cleanup(func() { l.Close() })
	go func() {
		defer close(gone)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		for {
			pkt, err := packets.ReadPacket(c)
			if err != nil {
				return
			}
			answer(c, pkt)
		}
	}()
	return Profile{Broker: "mqtt://" + l.Addr().String(), LocalPlaintext: true, Username: "owner", Password: "do-not-print"}, gone
}

// polite answers as a broker should.
func polite(c net.Conn, pkt packets.ControlPacket) {
	switch p := pkt.(type) {
	case *packets.ConnectPacket:
		packets.NewControlPacket(packets.Connack).Write(c)
	case *packets.SubscribePacket:
		ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
		ack.MessageID, ack.ReturnCodes = p.MessageID, make([]byte, len(p.Topics))
		ack.Write(c)
	case *packets.PublishPacket:
		ack := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
		ack.MessageID = p.MessageID
		ack.Write(c)
	case *packets.PingreqPacket:
		packets.NewControlPacket(packets.Pingresp).Write(c)
	}
}

func dialed(t *testing.T, p Profile) Session {
	t.Helper()
	s, err := Paho{}.Connect(t.Context(), p, Will{Topic: root + "/trial/available", Payload: "offline", Retained: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// A broker that grants more than was asked for ended the whole program: the library indexes the
// topics by the answer. Go ends a panic with status 2, which the unit takes for good.
func TestBrokerGrantingTooMuchIsOnlyALostConnection(t *testing.T) {
	p, _ := hostile(t, func(c net.Conn, pkt packets.ControlPacket) {
		if sub, ok := pkt.(*packets.SubscribePacket); ok {
			ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			ack.MessageID, ack.ReturnCodes = sub.MessageID, make([]byte, len(sub.Topics)+1)
			ack.Write(c)
			return
		}
		polite(c, pkt)
	})
	if err := dialed(t, p).Subscribe(t.Context(), []string{birth}); err == nil {
		t.Fatal("took an answer to another question")
	}
}

// Anyone who may publish to one of the bridge's topics chooses how large a message is, and the
// library makes room for it before the bridge can look.
func TestLargeMessageDoesNotTakeTheMemory(t *testing.T) {
	const size = 200 << 20
	for _, when := range []string{"login", "message"} {
		t.Run(when, func(t *testing.T) {
			p, _ := hostile(t, func(c net.Conn, pkt packets.ControlPacket) {
				_, login := pkt.(*packets.ConnectPacket)
				if login == (when == "login") {
					c.Write([]byte{packets.Publish << 4, size&127 | 128, size>>7&127 | 128, size>>14&127 | 128, size >> 21})
					return
				}
				polite(c, pkt)
			})
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			ctx, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			s, err := Paho{}.Connect(ctx, p, Will{Topic: root + "/trial/available", Payload: "offline", Retained: true})
			if (err != nil) != (when == "login") {
				t.Fatal("connection:", err)
			}
			if err == nil {
				defer s.Close()
				s.Subscribe(ctx, []string{birth})
				<-ctx.Done()
			}
			runtime.ReadMemStats(&after)
			if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 20 {
				t.Errorf("took %d MB for a message of which nothing came", used)
			}
		})
	}
}

// Nor may it be the end of the connection: then anyone could keep the bridge away.
func TestLargeMessageIsPassedOver(t *testing.T) {
	p, _ := hostile(t, func(c net.Conn, pkt packets.ControlPacket) {
		polite(c, pkt)
		if _, ok := pkt.(*packets.SubscribePacket); ok {
			for _, size := range []int{3 << 20, largest, 6} {
				m := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
				m.TopicName, m.Payload = birth, []byte(strings.Repeat("x", size))
				m.Write(c)
			}
		}
	})
	s := dialed(t, p)
	if err := s.Subscribe(t.Context(), []string{birth}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-s.Messages():
		if m.Payload != "xxxxxx" {
			t.Errorf("handed on %d bytes", len(m.Payload))
		}
	case <-s.Lost():
		t.Error("lost the connection")
	case <-time.After(5 * time.Second):
		t.Error("the message after it never came")
	}
}

// Nothing that a broker sends may end the program. Each of these is one connection.
func TestAnyPacketIsSurvived(t *testing.T) {
	sandbox(t)
	bodies := [][]byte{{}, {0}, {0, 0}, {0, 1}, {0, 1, 0}, {0, 1, 0, 0, 0}, {255, 255}, {0, 1, 128}, {0, 3, 'a', '/', 'b', 0, 1, 'x'}}
	var wg sync.WaitGroup
	limit := make(chan struct{}, 16)
	for kind := range byte(16) {
		for _, flags := range []byte{0, 2, 15} {
			for _, body := range bodies {
				l, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				go func() {
					defer l.Close()
					c, err := l.Accept()
					if err != nil {
						return
					}
					defer c.Close()
					for {
						pkt, err := packets.ReadPacket(c)
						if err != nil {
							return
						}
						switch pkt.(type) {
						case *packets.SubscribePacket, *packets.PublishPacket:
							c.Write(append([]byte{kind<<4 | flags, byte(len(body))}, body...))
						default:
							polite(c, pkt)
						}
					}
				}()
				limit <- struct{}{}
				wg.Add(1)
				go func() {
					defer func() { <-limit; wg.Done() }()
					p := Profile{Broker: "mqtt://" + l.Addr().String(), LocalPlaintext: true}
					s, err := Paho{}.Connect(t.Context(), p, Will{Topic: "a", Payload: "offline", Retained: true})
					if err != nil {
						t.Error(err)
						return
					}
					defer s.Close()
					ctx, stop := context.WithTimeout(t.Context(), 30*time.Millisecond)
					defer stop()
					s.Subscribe(ctx, []string{birth})
					s.Publish(ctx, "a", "b", true)
				}()
			}
		}
	}
	wg.Wait()
}
