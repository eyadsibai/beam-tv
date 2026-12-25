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

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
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
		// The empty line can use CRLF or LF, independent of how the
		// previous line ended.
		if !bytes.HasSuffix(h, []byte("\n\r\n")) && !bytes.HasSuffix(h, []byte("\n\n")) {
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

const maxHTTPBody = 1 << 20

func (s *Sim) serveHTTP(c net.Conn, port int) {
	in := bufio.NewReaderSize(c, 64*1024)
	for {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		req, host, err := readRequest(in)
		if err != nil {
			return
		}
		// Do not read or close the request body until the client knows
		// whether to send it. Closing an unread body can also block.
		if req.ContentLength > maxHTTPBody {
			writeHTTPResponse(c, req, http.StatusRequestEntityTooLarge, `{"error": "request body too large"}`, true)
			return
		}
		if expect := strings.TrimSpace(strings.Join(req.Header.Values("Expect"), ",")); expect != "" {
			if !req.ProtoAtLeast(1, 1) || !strings.EqualFold(expect, "100-continue") {
				writeHTTPResponse(c, req, http.StatusExpectationFailed, `{"error": "unsupported expectation"}`, true)
				return
			}
			if req.ContentLength != 0 {
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := io.WriteString(c, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
					return
				}
			}
		}
		body, err := io.ReadAll(io.LimitReader(req.Body, maxHTTPBody+1))
		if len(body) > maxHTTPBody {
			writeHTTPResponse(c, req, http.StatusRequestEntityTooLarge, `{"error": "request body too large"}`, true)
			return
		}
		if err != nil {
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
		if writeHTTPResponse(c, req, code, reply, req.Close) != nil || req.Close {
			return
		}
	}
}

func writeHTTPResponse(c net.Conn, req *http.Request, code int, reply string, closeConn bool) error {
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	// Carry the originating request so Response.Write suppresses the body
	// for HEAD while preserving its Content-Length.
	response := http.Response{StatusCode: code, ProtoMajor: 1, ProtoMinor: 1, Close: closeConn, Request: req,
		Header: http.Header{"Content-Type": {"application/json"}},
		Body:   io.NopCloser(strings.NewReader(reply)), ContentLength: int64(len(reply))}
	return response.Write(c)
}

func (s *Sim) replyLocked(req *http.Request, host any, port int, body []byte) (int, string) {
	encode := func(code int, v *py.Object) (int, string) { return code, py.Dumps(v, true) }
	path := req.URL.EscapedPath()
	if req.Method == "GET" && path == "/setup/eureka_info" {
		// Host is the only variable request data retained by Eureka.
		hostName, hasHost := host.(string)
		if !s.admitHistoryLocked(len(hostName)) {
			return encode(http.StatusServiceUnavailable, simkit.Dict("error", "simulator history full; clear or reset"))
		}
		if hasHost {
			// Trimming can leave a short Host backed by a much larger header.
			// Retain just the bytes charged to the budget.
			host = strings.Clone(hostName)
		}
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
		info.Set("manufacturer", "Google Inc.").Set("ssdp_udn", s.udn).Set("capabilities", simkit.Dict("display_supported", true))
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
