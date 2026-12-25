package mqtt

import (
	"bufio"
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
	"syscall"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// Paho only opens the configured TCP endpoint. Do not let the MQTT library
// route credentials through an inherited proxy, URL or redirect.
type Paho struct{}

type connection struct {
	client    paho.Client
	messages  chan Message
	dead      atomic.Bool
	dialError atomic.Value
	ctx       context.Context
	cancel    context.CancelFunc
	in        atomic.Pointer[incoming]
	will      Will
	settled   atomic.Bool // the broker has confirmed that the will's topic doesn't say "online"
}

func isTLSFailure(err error) bool {
	var verify *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	return errors.As(err, &verify) || errors.As(err, &record)
}

// netdial calls this for each numeric candidate immediately before
// connect, including answers from the operating system for .local.
func privateEndpoint(_ context.Context, _, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !homeIP(ap.Addr()) {
		return errHomeOnly
	}
	return nil
}

func (Paho) Connect(ctx context.Context, p Profile, will Will) (Session, error) {
	u, e := url.Parse(p.Broker)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Port() == "" || will.Topic == "" {
		return nil, errConnect
	}
	d := netdial.Dialer{Timeout: 7 * time.Second}
	var dial func(context.Context, string, string) (net.Conn, error)
	switch u.Scheme {
	case "mqtt":
		if !p.permitsPlaintext(u.Hostname()) {
			return nil, errConnect
		}
		d.ControlContext = privateEndpoint
		dial = d.DialContext
	case "mqtts":
		if p.TLS == nil || p.TLS.ServerName != u.Hostname() || p.TLS.InsecureSkipVerify || p.TLS.MinVersion < tls.VersionTLS12 {
			return nil, errConnect
		}
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			return d.DialTLS(ctx, network, address, p.TLS.Clone())
		}
	default:
		return nil, errConnect
	}
	live, cancel := context.WithCancel(context.Background())
	s := &connection{messages: make(chan Message, 8), ctx: live, cancel: cancel, will: will}
	// The MQTT 3.1.1 connection has a stable client ID, no persistent
	// subscription, no queued actions and no library background reconnect.
	id := fmt.Sprintf("rk%x", sha256.Sum256([]byte(will.Topic)))[:23]
	opts := paho.NewClientOptions().AddBroker("tcp://"+u.Host).SetClientID(id).
		SetUsername(p.Username).SetPassword(p.Password).SetProtocolVersion(4).
		SetCleanSession(true).SetResumeSubs(false).SetAutoReconnect(false).SetConnectRetry(false).
		SetKeepAlive(25*time.Second).SetPingTimeout(5*time.Second).SetWriteTimeout(5*time.Second).
		SetConnectTimeout(8*time.Second).SetOrderMatters(true).
		SetWill(will.Topic, will.Payload, 1, will.Retained).
		SetCustomOpenConnectionFn(func(_ *url.URL, _ paho.ClientOptions) (net.Conn, error) {
			c, err := dial(ctx, "tcp", u.Host)
			if err != nil {
				switch {
				case errors.Is(err, errHomeOnly):
					s.dialError.Store(errHomeOnly)
				case isTLSFailure(err):
					s.dialError.Store(errTLS)
				case errors.Is(err, syscall.ECONNREFUSED):
					s.dialError.Store(errPort)
				default:
					s.dialError.Store(errReach)
				}
				return nil, err
			}
			in := &incoming{Conn: c, in: bufio.NewReader(c)}
			s.in.Store(in)
			return in, nil
		}).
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
	token := s.client.Connect()
	if wait(ctx, token) != nil {
		answered := false
		select {
		case <-token.Done(): // only then may its answer be read
			answered = true
		default:
		}
		s.Close()
		if issue, ok := s.dialError.Load().(error); ok {
			return nil, issue
		}
		if reply, ok := token.(*paho.ConnectToken); ok && answered {
			switch reply.ReturnCode() {
			case packets.ErrRefusedBadUsernameOrPassword, packets.ErrRefusedNotAuthorised:
				return nil, errLogin
			}
		}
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

// Close says goodbye only when the broker needn't publish the will: after a goodbye it doesn't,
// and "online" would stay.
func (c *connection) Close() {
	if !c.dead.Swap(true) {
		c.cancel()
		if in := c.in.Load(); in != nil && !c.settled.Load() {
			in.Close()
		}
		c.client.Disconnect(250)
	}
}

func (c *connection) Publish(ctx context.Context, k, v string, retain bool) error {
	if ctx.Err() != nil || !c.client.IsConnectionOpen() {
		return ErrLink
	}
	if k == c.will.Topic {
		c.settled.Store(false)
	}
	err := wait(ctx, c.client.Publish(k, 1, retain, v))
	if k == c.will.Topic && v != "online" && err == nil {
		c.settled.Store(true)
	}
	return err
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
	if in := c.in.Load(); in != nil {
		in.topics.Store(int32(len(requested)))
	}
	token := c.client.SubscribeMultiple(requested, nil)
	if err := wait(ctx, token); err != nil {
		return err
	}
	granted, ok := token.(*paho.SubscribeToken)
	if !ok || len(granted.Result()) != len(requested) {
		return errSubscribe
	}
	for topic := range requested {
		if q, subscribed := granted.Result()[topic]; !subscribed || q != 0 {
			return errSubscribe
		}
	}
	return nil
}
