package heos

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
)

// Every read returns bytes from the supplied reply or EOF. No dial, listener,
// goroutine, timer or simulator startup is needed to exercise the real command
// reader, including unsolicited events and a reply split across read chunks.
// Only Read and Write may be used by conn.command and the reply consumers.
type fuzzReplyConn struct {
	net.Conn
	input *bytes.Reader
}

func (c fuzzReplyConn) Read(p []byte) (int, error)  { return c.input.Read(p) }
func (c fuzzReplyConn) Write(p []byte) (int, error) { return len(p), nil }

func FuzzHEOSReply(f *testing.F) {
	f.Add(uint8(0), []byte("{\"heos\":{\"command\":\"player/get_players\",\"result\":\"success\"},\"payload\":[{\"pid\":1,\"ip\":\"192.0.2.10\",\"name\":\"Fixture\"}]}\r\n"))
	f.Add(uint8(1), []byte("{\"heos\":{\"command\":\"event/player_volume_changed\",\"message\":\"pid=1&level=14\"}}\r\n{\"heos\":{\"command\":\"player/get_volume\",\"result\":\"success\",\"message\":\"pid=1&level=20\"}}\r\n"))
	f.Add(uint8(1), []byte("{\"heos\":{\"command\":\"player/get_volume\",\"result\":\"success\",\"message\":\"level=101\"}}\r\n"))
	f.Add(uint8(2), []byte("{\"heos\":{\"command\":\"player/get_mute\",\"result\":\"success\",\"message\":\"state=on\"}}\r\n"))
	f.Add(uint8(3), []byte("{\"heos\":{\"command\":\"player/get_play_state\",\"result\":\"fail\",\"message\":\"eid=1&text=bad%26invalid%ZZ\"}}\r\n"))
	f.Add(uint8(0), []byte("{\"heos\":{\"command\":\"player/get_players\",\"result\":\"success\"},\"payload\":[null,{},[1],{\"pid\":[]}]}\r\n"))
	f.Add(uint8(1), []byte(strings.Repeat("x", maxReply+1)+"\r\n"))
	f.Add(uint8(1), []byte(`{"heos":{"command":"player/get_volume","result":"success","message":"level=20"},"padding":"`+strings.Repeat("x", maxReply)+"\"}\r\n"))
	f.Add(uint8(0), []byte("\xff\x00\r\n{"))
	f.Add(uint8('M'), []byte("[1A")) // retained from a fuzz run
	f.Add(uint8(0), []byte(strings.Repeat("[", 11000)+strings.Repeat("]", 11000)))
	f.Fuzz(func(t *testing.T, target uint8, reply []byte) {
		if len(reply) > maxReply+65536 {
			return // one command's bounded line buffer plus a read chunk
		}
		// Exercise the exact parser even when the frame is truncated before
		// CRLF, then the consumers with their actual framing and size checks.
		if len(reply) <= maxReply {
			parse(reply)
		}
		c := &conn{ctx: context.Background(), net: fuzzReplyConn{input: bytes.NewReader(reply)}, host: "192.0.2.10", peer: "192.0.2.10"}
		s := &Speaker{host: c.host}
		var err error
		switch target % 4 {
		case 0:
			var pid string
			pid, err = s.findPlayer(c)
			if err == nil && !pidPattern.MatchString(pid) {
				t.Fatal("invalid player ID accepted")
			}
		case 1:
			v, e := s.level(c, "1")
			err = e
			if err == nil && (!v.Known || v.Level < 0 || v.Level > 100) {
				t.Fatal("invalid volume accepted")
			}
		case 2:
			_, err = s.muted(c, "1")
		case 3:
			_, err = s.playing(c, "1")
		}
		if err == nil && bytes.Index(reply, []byte("\r\n")) > maxReply {
			t.Fatal("accepted an oversized reply line")
		}
	})
}
