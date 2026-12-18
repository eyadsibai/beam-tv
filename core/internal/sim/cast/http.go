//go:build linux || darwin

package cast

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

// Eureka distinguishes an absent Host header from an explicitly empty Host.
// net/http removes the Host line while parsing, so inspect the bounded header
// before using its request parser. The same TCP connection can serve subsequent
// requests; the reader retains any bytes already received.
func readRequest(in *bufio.Reader) (*http.Request, any, error) {
	for n := 1; n <= in.Size(); n++ {
		h, err := in.Peek(n)
		if err != nil {
			return nil, nil, err
		}
		if !bytes.HasSuffix(h, []byte("\r\n\r\n")) && !bytes.HasSuffix(h, []byte("\n\n")) {
			continue
		}
		var host any
		for _, line := range bytes.Split(h, []byte("\n"))[1:] {
			key, val, ok := bytes.Cut(line, []byte(":"))
			if ok && strings.EqualFold(string(key), "Host") {
				host = strings.TrimLeft(strings.TrimSuffix(string(val), "\r"), " \t")
				break
			}
		}
		req, err := http.ReadRequest(in)
		return req, host, err
	}
	return nil, nil, errors.New("HTTP header too long")
}

func (s *Sim) serveHTTP(c net.Conn, port int) {
	in := bufio.NewReaderSize(c, 64*1024)
	for {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		req, host, err := readRequest(in)
		if err != nil {
			return
		}
		body, err := io.ReadAll(io.LimitReader(req.Body, 1<<20+1))
		if err != nil || len(body) > 1<<20 {
			return
		}
		req.Body.Close()
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		code, reply := s.replyLocked(req, host, port, body)
		s.mu.Unlock()
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		// Python's test server sends HTTP/1.1, with a JSON body on every
		// supported path (even errors).
		response := http.Response{StatusCode: code, ProtoMajor: 1, ProtoMinor: 1, Close: req.Close,
			Header: http.Header{"Content-Type": {"application/json"}},
			Body:   io.NopCloser(strings.NewReader(reply)), ContentLength: int64(len(reply))}
		if response.Write(c) != nil || req.Close {
			return
		}
	}
}

func (s *Sim) replyLocked(req *http.Request, host any, port int, body []byte) (int, string) {
	encode := func(code int, v *py.Object) (int, string) { return code, py.Dumps(v, true) }
	path := req.URL.EscapedPath()
	if req.Method == "GET" && path == "/setup/eureka_info" {
		s.eureka = append(s.eureka, simkit.Dict("port", port, "host", host))
		if s.noEureka || s.noHTTPS && port == HTTPSPort {
			return 404, "{}"
		}
		if s.eureka403 && host != "" {
			return 403, "{}"
		}
		info := py.NewObject()
		if s.model != "" {
			info.Set("model_name", s.model)
		}
		info.Set("manufacturer", "Google Inc.").Set("ssdp_udn", udn).Set("capabilities", simkit.Dict("display_supported", true))
		reply := simkit.Dict("device_info", info)
		if s.name != "" {
			reply.Set("name", s.name)
		}
		return encode(200, reply)
	}
	if port == HTTPPort {
		switch {
		case req.Method == "GET" && path == "/_sim/state":
			return encode(200, s.stateLocked())
		case req.Method == "POST" && path == "/_sim/set":
			if len(body) == 0 {
				body = []byte("{}")
			}
			v, err := py.Load(body)
			if err == nil {
				err = s.applyLocked(py.AsObject(v))
			}
			if err != nil {
				return encode(400, simkit.Dict("error", err.Error()))
			}
			return encode(200, s.stateLocked())
		}
	}
	if req.Method != "GET" && req.Method != "POST" {
		return encode(501, simkit.Dict("error", fmt.Sprintf("Unsupported method (%s)", py.Repr(req.Method))))
	}
	return 404, "{}"
}
