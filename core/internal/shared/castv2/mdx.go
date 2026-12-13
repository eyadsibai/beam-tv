package castv2

import (
	"context"
	"errors"
	"time"
)

// MDXWait is how long ScreenID waits for the YouTube app's answer (pychromecast's 10 s).
var MDXWait = 10 * time.Second

// ErrNoScreen is a YouTube app that didn't say its screen id.
var ErrNoScreen = errors.New("the YouTube app didn't name its screen")

// ScreenID asks the YouTube app at transport for its lounge screen id
// (getMdxSessionStatus, answered by mdxSessionStatus, which carries no requestId), for
// YouTube's lounge to tell it what to play. ErrNoScreen when it doesn't say within
// MDXWait.
func (c *Conn) ScreenID(ctx context.Context, transport string) (string, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	p, err := c.Await(ctx, MDXWait, func(m Message, p Payload) bool {
		return m.Namespace == NSMDX && m.Source == transport && Type(p) == "mdxSessionStatus"
	}, func(ctx context.Context) error {
		return c.Send(ctx, transport, NSMDX, Payload{"type": "getMdxSessionStatus", "requestId": id})
	})
	if err != nil {
		if _, ok := err.(TimeoutError); ok {
			return "", ErrNoScreen
		}
		return "", err
	}
	screen := str(obj(p, "data"), "screenId")
	if screen == "" {
		return "", ErrNoScreen
	}
	return screen, nil
}
