package heos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// maxReply is the longest answer taken: get_players is a few KiB, the rest a few hundred
// bytes.
const maxReply = 256 * 1024

// dial connects to the speaker (a var, so tests can hold it to loopback).
var dial speakerutil.Dial = (&net.Dialer{}).DialContext

// conn is one connection to a speaker's CLI. A command is a line,
// heos://group/command?attr=value&...; each answer is one JSON object on a line, and
// unrelated lines (change events, "command under process") are skipped (spec 3.2).
type conn struct {
	ctx  context.Context
	net  net.Conn
	stop func() bool
	host string // in its usual form, as the messages about a connection say it
	peer string // the address reached, which get_players lists when the host is a name
	buf  []byte
}

// connect opens a connection that ends with ctx: at its deadline, or when it's cancelled,
// whatever read or write is waiting gives up.
func (s *Speaker) connect(ctx context.Context) (*conn, error) {
	host, err := speakerutil.CheckHost(s.host)
	if err != nil {
		return nil, err
	}
	nc, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(s.port)))
	if err != nil {
		if ctx.Err() != nil || speakerutil.TimedOut(err) {
			return nil, speakerutil.Fail(device.ErrNoAnswer, fmt.Sprintf("%s didn't answer (HEOS, port %d)", s.host, s.port), err)
		}
		why, ok := speakerutil.Why(err)
		if !ok {
			why = err.Error()
		}
		return nil, speakerutil.Fail(device.ErrUnreachable, fmt.Sprintf("can't reach %s (HEOS, port %d): %s", s.host, s.port, why), err)
	}
	c := &conn{ctx: ctx, net: nc, host: host, peer: host}
	c.stop = context.AfterFunc(ctx, func() { nc.SetDeadline(time.Unix(1, 0)) })
	if a, ok := nc.RemoteAddr().(*net.TCPAddr); ok {
		c.peer = a.AddrPort().Addr().Unmap().String()
	}
	return c, nil
}

func (c *conn) close() {
	c.stop()
	c.net.Close()
}

// late is no answer by the deadline, and lost a connection that broke.
func (c *conn) late() error {
	return speakerutil.Fail(device.ErrNoAnswer, c.host+" didn't answer in time (HEOS)", c.ctx.Err())
}

func (c *conn) lost(err error) error {
	if c.ctx.Err() != nil || speakerutil.TimedOut(err) {
		return c.late()
	}
	why, ok := speakerutil.Why(err)
	if !ok {
		why = err.Error()
	}
	return speakerutil.Fail(device.ErrNoAnswer, fmt.Sprintf("lost %s (HEOS): %s", c.host, why), err)
}

func (c *conn) tooLong() error {
	return speakerutil.Fail(device.ErrBadReply, c.host+" sent an answer that's too long (HEOS)", nil)
}

// line is the next \r\n-ended line, within the size limit.
func (c *conn) line() ([]byte, error) {
	chunk := make([]byte, 65536)
	for {
		if i := bytes.Index(c.buf, []byte("\r\n")); i >= 0 {
			line := c.buf[:i]
			c.buf = c.buf[i+2:]
			if len(line) > maxReply {
				return nil, c.tooLong()
			}
			return line, nil
		}
		if c.ctx.Err() != nil {
			return nil, c.late()
		}
		if len(c.buf) > maxReply {
			return nil, c.tooLong()
		}
		n, err := c.net.Read(chunk)
		c.buf = append(c.buf, chunk[:n]...)
		switch {
		case n > 0 || err == nil:
		case errors.Is(err, io.EOF):
			return nil, speakerutil.Fail(device.ErrNoAnswer, c.host+" closed the connection (HEOS)", err)
		default:
			return nil, c.lost(err)
		}
	}
}

// command runs name (player/get_volume, say) with its attributes (name, value, ...), and
// returns the fields of the answer's message and its payload.
func (c *conn) command(name string, attrs ...string) (map[string]string, any, error) {
	var b strings.Builder
	b.WriteString("heos://" + name)
	for i := 0; i+1 < len(attrs); i += 2 {
		b.WriteByte("?&"[min(i, 1)])
		b.WriteString(attrs[i] + "=" + quote.Replace(attrs[i+1]))
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(c.net, b.String()); err != nil {
		return nil, nil, c.lost(err)
	}
	for {
		line, err := c.line()
		if err != nil {
			return nil, nil, err
		}
		if len(bytes.Trim(line, " \t\n\r\v\f")) == 0 {
			continue
		}
		reply, head := parse(line)
		if head == nil {
			return nil, nil, speakerutil.Fail(device.ErrBadReply, c.host+" answered something that isn't HEOS", nil)
		}
		said, message := "", ""
		if head.Has("command") { // (the spec's own examples pad it with spaces: " player/ get_volume ")
			said = strings.Join(py.Fields(py.Str(head.Get("command"))), "")
		}
		if head.Has("message") {
			message = py.Str(head.Get("message"))
		}
		if said != name || strings.HasPrefix(message, "command under process") {
			continue // an event, or the real answer is still to come
		}
		fields := messageFields(message)
		if head.Get("result") == "success" {
			return fields, reply.Get("payload"), nil
		}
		return nil, nil, c.refused(name, message, fields)
	}
}

// refused is the speaker's own reason for refusing name: its text, else its error's
// number, else all it said; on one line, and no more than 200 characters of it.
func (c *conn) refused(name, message string, fields map[string]string) error {
	why := message
	if fields["text"] != "" {
		why = fields["text"]
	} else if fields["eid"] != "" {
		why = "error " + fields["eid"]
	}
	if why = py.Head(speakerutil.Printable(why), 200); why == "" {
		why = "it failed"
	}
	return speakerutil.Fail(device.ErrRefused, fmt.Sprintf("%s refused %s: %s", c.host, name, why), nil)
}

// parse is an answer and its "heos" object, nil when it hasn't one.
func parse(line []byte) (reply, head *py.Object) {
	reply = speakerutil.JSONObject(line)
	return reply, py.AsObject(reply.Get("heos"))
}

// quote encodes '&', '=' and '%' in an attribute's value (spec 3.1).
var quote = strings.NewReplacer("%", "%25", "&", "%26", "=", "%3D")

// messageFields is "pid=1&level=30" as {"pid": "1", "level": "30"}, with %26, %3D and %25
// decoded.
func messageFields(message string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(message, "&") {
		if k, v, ok := strings.Cut(part, "="); ok {
			out[py.Strip(k)] = py.Unquote(py.Strip(v))
		}
	}
	return out
}
