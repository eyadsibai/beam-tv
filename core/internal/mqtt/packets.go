package mqtt

import (
	"bufio"
	"errors"
	"io"
	"net"
	"sync/atomic"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

// largest is more than any packet meant for the bridge: a topic of 384 bytes and 256 of payload.
const largest = 4 << 10

var errPacket = errors.New("not a packet for this connection")

// incoming stands between the broker and the library. The library makes room for a packet of
// whatever length is announced, up to 256 MB, and takes it that a subscription is answered with as
// many results as it had topics: it ends the program when there are more.
type incoming struct {
	net.Conn
	in     *bufio.Reader
	head   []byte // of the packet that comes now, not read yet
	left   int    // of its body
	topics atomic.Int32
}

func (c *incoming) Read(p []byte) (int, error) {
	for len(c.head) == 0 && c.left == 0 {
		if err := c.next(); err != nil {
			return 0, err
		}
	}
	if len(c.head) > 0 {
		n := copy(p, c.head)
		c.head = c.head[n:]
		return n, nil
	}
	n, err := c.in.Read(p[:min(len(p), c.left)])
	c.left -= n
	return n, err
}

// next takes the head of a packet. Anybody may publish a message that's too large: it's thrown
// away as it comes, and the connection goes on.
func (c *incoming) next() error {
	kind, err := c.in.ReadByte()
	if err != nil {
		return err
	}
	head, length := []byte{kind}, 0
	for shift := 0; ; shift += 7 {
		b, err := c.in.ReadByte()
		if err != nil {
			return err
		}
		if shift > 21 {
			return errPacket
		}
		head = append(head, b)
		length |= int(b&127) << shift
		if b < 128 {
			break
		}
	}
	switch {
	case kind>>4 == packets.Suback && length != 2+int(c.topics.Load()):
		return errPacket
	case length <= largest:
		c.head, c.left = head, length
	case kind>>4 != packets.Publish:
		return errPacket
	default:
		_, err := io.CopyN(io.Discard, c.in, int64(length))
		return err
	}
	return nil
}
