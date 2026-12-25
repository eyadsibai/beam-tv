package mqtt

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

// Paho only opens the configured TCP endpoint. Do not let the MQTT library
// route credentials through an inherited proxy, URL or redirect.
type Paho struct{}

type connection struct {
	client   paho.Client
	messages chan Message
	dead     atomic.Bool
	ctx      context.Context
	cancel   context.CancelFunc
}

func (Paho) Connect(ctx context.Context, p Profile, will Will) (Session, error) {
	u, e := url.Parse(p.Broker)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Port() == "" || will.Topic == "" {
		return nil, errConnect
	}
	d := &net.Dialer{Timeout: 7 * time.Second}
	var dial func(context.Context, string, string) (net.Conn, error)
	switch u.Scheme {
	case "mqtt":
		ip, err := netip.ParseAddr(u.Hostname())
		if !p.LocalPlaintext || err != nil || !ip.IsLoopback() {
			return nil, errConnect
		}
		dial = d.DialContext
	case "mqtts":
		if p.TLS == nil || p.TLS.ServerName != u.Hostname() || p.TLS.InsecureSkipVerify || p.TLS.MinVersion < tls.VersionTLS12 {
			return nil, errConnect
		}
		dial = (&tls.Dialer{NetDialer: d, Config: p.TLS.Clone()}).DialContext
	default:
		return nil, errConnect
	}
	live, cancel := context.WithCancel(context.Background())
	s := &connection{messages: make(chan Message, 8), ctx: live, cancel: cancel}
	// The MQTT 3.1.1 connection has a stable client ID, no persistent
	// subscription, no queued actions and no library background reconnect.
	id := fmt.Sprintf("rk%x", sha256.Sum256([]byte(will.Topic)))[:23]
	opts := paho.NewClientOptions().AddBroker("tcp://"+u.Host).SetClientID(id).
		SetUsername(p.Username).SetPassword(p.Password).SetProtocolVersion(4).
		SetCleanSession(true).SetResumeSubs(false).SetAutoReconnect(false).SetConnectRetry(false).
		SetKeepAlive(25*time.Second).SetPingTimeout(5*time.Second).SetWriteTimeout(5*time.Second).
		SetConnectTimeout(8*time.Second).SetOrderMatters(true).
		SetWill(will.Topic, will.Payload, 1, will.Retained).
		SetCustomOpenConnectionFn(func(_ *url.URL, _ paho.ClientOptions) (net.Conn, error) { return dial(ctx, "tcp", u.Host) }).
		SetConnectionLostHandler(func(paho.Client, error) { cancel() })
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		if len(m.Payload()) > 256 || len(m.Topic()) > 384 {
			return
		}
		msg := Message{Topic: m.Topic(), Payload: string(m.Payload()), At: time.Now(), Retained: m.Retained(), Duplicate: m.Duplicate(), QoS: m.Qos()}
		select {
		case s.messages <- msg:
		case <-live.Done():
		default:
		} // Never block the protocol loop on a device.
	})
	s.client = paho.NewClient(opts)
	if wait(ctx, s.client.Connect()) != nil {
		s.Close()
		return nil, errConnect
	}

	return s, nil
}

func wait(ctx context.Context, t paho.Token) error {
	guard := time.NewTimer(6 * time.Second)
	defer guard.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-guard.C:
		return ErrLink
	case <-t.Done():
		if t.Error() != nil {
			return ErrLink
		}
		return nil
	}
}

func (c *connection) Messages() <-chan Message { return c.messages }
func (c *connection) Lost() <-chan struct{}    { return c.ctx.Done() }

func (c *connection) Close() {
	if !c.dead.Swap(true) {
		c.cancel()
		c.client.Disconnect(250)
	}
}

func (c *connection) Publish(ctx context.Context, k, v string, retain bool) error {
	if ctx.Err() != nil || !c.client.IsConnectionOpen() {
		return ErrLink
	}
	return wait(ctx, c.client.Publish(k, 1, retain, v))
}
func (c *connection) Subscribe(ctx context.Context, topics []string) error {
	if len(topics) == 0 || ctx.Err() != nil {
		return ErrLink
	}
	requested := map[string]byte{}
	for _, topic := range topics {
		if strings.ContainsAny(topic, "+#") || topic == "" {
			return errors.New("use literal command topics")
		}
		requested[topic] = 0
	}
	token := c.client.SubscribeMultiple(requested, nil)
	if err := wait(ctx, token); err != nil {
		return err
	}
	granted, ok := token.(*paho.SubscribeToken)
	if !ok || len(granted.Result()) != len(requested) {
		return ErrLink
	}
	for topic := range requested {
		if q, subscribed := granted.Result()[topic]; !subscribed || q != 0 {
			return ErrLink
		}
	}
	return nil
}
