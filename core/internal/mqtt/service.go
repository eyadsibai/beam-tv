package mqtt

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A transport must disable automatic reconnect and both offline queues.
// The service controls backoff, retained inventory and subscriptions.
type Connector interface {
	Connect(context.Context, Profile, Will) (Session, error)
}

var errConnect = errors.New("MQTT connection failed; check the broker, credentials and access rules")

var (
	errLogin     = errors.New("MQTT broker refused the login; check the username, password and access rules")
	errTLS       = errors.New("MQTT TLS failed; check the broker name, port and trusted CA")
	errHomeOnly  = errors.New("MQTT plaintext refused: this broker address is outside the home network")
	errPort      = errors.New("MQTT broker refused the connection; check the port and that the broker is running")
	errReach     = errors.New("MQTT broker unreachable; check the host and network")
	errSubscribe = errors.New("MQTT broker refused the command subscription; check the access rules")
)

// Only messages written here, never transport strings, reach the terminal.
func connectionMessage(err error) string {
	for _, cause := range []error{errLogin, errTLS, errHomeOnly, errPort, errReach, errSubscribe, ErrLink} {
		if errors.Is(err, cause) {
			return cause.Error()
		}
	}
	return errConnect.Error()
}

func Run(ctx context.Context, conn Connector, dir string, p Profile, targets []Target, mode string, report func(string)) error {
	var prior string
	say := func(text string) {
		if report != nil && text != prior {
			report(text)
			prior = text
		}
	}
	guard, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	release, err := config.LockState(guard, "mqtt.lock")
	if err != nil {
		return errors.New("stop the current MQTT service before changing it")
	}
	defer release()
	path := filepath.Join(dir, "discovery.json")
	switch mode {
	case "review":
		_, err := Review(p, path, targets)
		return err
	case "withdraw":
		m, err := readManifest(path, p.Broker)
		if err != nil || len(m.Topics) == 0 {
			return err
		}
		short, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		session, err := conn.Connect(short, p, Will{Topic: root + "/" + m.Installation + "/available", Payload: "offline", Retained: true})
		if err != nil {
			return errors.New(connectionMessage(err))
		}
		defer session.Close()
		if err := Withdraw(short, session, path, p.Broker); err != nil {
			return errors.New("incomplete MQTT removal; retry with the original credentials")
		}
		return nil
	case "serve":
		if len(targets) == 0 {
			return errors.New("no approved MQTT targets; withdraw for an empty list")
		}
	default:
		return errors.New("choose review, serve or withdraw")
	}
	delay := time.Second
	for ctx.Err() == nil {
		bridge, err := Open(p, path, targets)
		if err != nil {
			return err
		}
		bridge.notify = report
		bridge.connected = func() {
			var names []string
			for _, t := range bridge.targets {
				if len(t.Fields) > 0 {
					names = append(names, t.Name)
				}
			}
			line := "connected, sharing " + strings.Join(names, ", ")
			if len(names) == 0 {
				line = "connected, no reviewed fields left"
			}
			if len(bridge.pending) > 0 {
				line += ". Run rimokon mqtt review to add: " + strings.Join(bridge.pending, ", ")
			}
			say(line)
		}
		start := time.Now()
		dial, end := context.WithTimeout(ctx, 10*time.Second)
		session, err := conn.Connect(dial, p, bridge.Will())
		end()
		if err == nil {
			err = bridge.Serve(ctx, session, 30*time.Second)
		}
		if errors.Is(err, ErrReview) {
			return ErrReview
		}
		if ctx.Err() == nil {
			say(connectionMessage(err))
		}
		// Device and broker errors may contain credentials or names of media.
		// No raw error or payload is suitable for the service journal.
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
			delay = min(2*delay, time.Minute)
		}
	}
	return nil
}
