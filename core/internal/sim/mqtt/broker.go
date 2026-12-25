// Package mqtt serves a scripted broker on one loopback socket. It uses
// the same upstream codec as the client. Production binaries never link it.
package mqtt

import (
	"errors"
	"net"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

type Broker struct {
	net.Listener
	Done                         chan error
	In                           chan *packets.PublishPacket
	Send                         chan *packets.PublishPacket
	RefuseLogin, RefuseSubscribe bool
}

// Start opens only the loopback listener. Call Accept after setting any
// failure switches. One connection is enough for one contract.
func Start() (*Broker, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &Broker{Listener: l, Done: make(chan error, 1), In: make(chan *packets.PublishPacket, 128), Send: make(chan *packets.PublishPacket, 8)}, nil
}

func (b *Broker) Serve() {
	c, err := b.Accept()
	if err == nil {
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		err = b.trial(c)
	}
	b.Done <- err
}

func (b *Broker) trial(c net.Conn) error {
	for {
		pkt, err := packets.ReadPacket(c)
		if err != nil {
			return err
		}
		switch p := pkt.(type) {
		case *packets.ConnectPacket:
			if p.ProtocolVersion != 4 || !p.CleanSession || p.WillTopic == "" || string(p.WillMessage) != "offline" || !p.WillRetain || p.WillQos != 1 || p.Username != "owner" || string(p.Password) != "do-not-print" {
				return errors.New("bad connect options")
			}
			ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
			if b.RefuseLogin {
				ack.ReturnCode = 5
			}
			if err := ack.Write(c); err != nil {
				return err
			}
			if b.RefuseLogin {
				return nil
			}
		case *packets.SubscribePacket:
			ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			ack.MessageID = p.MessageID
			for _, q := range p.Qoss {
				if q != 0 {
					return errors.New("may queue commands")
				}
				if b.RefuseSubscribe {
					q = 128
				}
				ack.ReturnCodes = append(ack.ReturnCodes, q)
			}
			if err := ack.Write(c); err != nil {
				return err
			}
			for len(b.Send) > 0 {
				if err := (<-b.Send).Write(c); err != nil {
					return err
				}
			}
		case *packets.PublishPacket:
			if p.Qos != 1 || !p.Retain {
				return errors.New("unconfirmed discovery or state")
			}
			ack := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
			ack.MessageID = p.MessageID
			if err := ack.Write(c); err != nil {
				return err
			}
			select {
			case b.In <- p:
			default:
				return errors.New("unbounded publication")
			}
		case *packets.PingreqPacket:
			if err := packets.NewControlPacket(packets.Pingresp).Write(c); err != nil {
				return err
			}
		case *packets.DisconnectPacket:
			return nil
		default:
			return errors.New("unexpected MQTT packet")
		}
	}
}
