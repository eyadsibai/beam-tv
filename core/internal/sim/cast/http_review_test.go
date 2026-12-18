//go:build linux || darwin

package cast

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func reviewHTTP(t *testing.T) (net.Conn, *bufio.Reader, string) {
	t.Helper()
	host := contract.Loopback(t, CastPort, HTTPPort, HTTPSPort)
	s, err := Start(Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	addr := net.JoinHostPort(host, strconv.Itoa(HTTPPort))
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(2 * time.Second))
	return c, bufio.NewReader(c), addr
}

func readHTTPReview(t *testing.T, in *bufio.Reader, method string, wantCode int) *http.Response {
	t.Helper()
	resp, err := http.ReadResponse(in, &http.Request{Method: method})
	if err != nil {
		t.Fatalf("reading HTTP %d response: %v", wantCode, err)
	}
	if resp.StatusCode != wantCode {
		t.Fatalf("got HTTP %d, want %d", resp.StatusCode, wantCode)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestHTTPExpectContinueBeforeBody(t *testing.T) {
	const body = `{"volume":42}`
	for _, tc := range []struct {
		name, header, body string
	}{
		{"fixed length", fmt.Sprintf("Content-Length: %d", len(body)), body},
		{"chunked", "Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(body), body)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in, addr := reviewHTTP(t)
			if _, err := fmt.Fprintf(c, "POST /_sim/set HTTP/1.1\r\nHost: %s\r\nExpect: 100-Continue\r\n%s\r\n\r\n", addr, tc.header); err != nil {
				t.Fatal(err)
			}
			readHTTPReview(t, in, "POST", http.StatusContinue)
			if _, err := io.WriteString(c, tc.body); err != nil {
				t.Fatal(err)
			}
			resp := readHTTPReview(t, in, "POST", http.StatusOK)
			var state struct{ Volume int }
			if err := json.NewDecoder(resp.Body).Decode(&state); err != nil || state.Volume != 42 {
				t.Fatalf("control reply: %+v, %v", state, err)
			}
			resp.Body.Close()
			if _, err := fmt.Fprintf(c, "GET /_sim/state HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", addr); err != nil {
				t.Fatal(err)
			}
			resp = readHTTPReview(t, in, "GET", http.StatusOK)
			state.Volume = 0
			if err := json.NewDecoder(resp.Body).Decode(&state); err != nil || state.Volume != 42 {
				t.Fatalf("state after expected body: %+v, %v", state, err)
			}
		})
	}
}

func TestHTTPRejectsExpectedBodyWithoutWaiting(t *testing.T) {
	for _, tc := range []struct {
		name, expect string
		length, code int
	}{
		{"too large", "100-continue", 1<<20 + 1, http.StatusRequestEntityTooLarge},
		{"unsupported expectation", "different", 12, http.StatusExpectationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in, addr := reviewHTTP(t)
			if _, err := fmt.Fprintf(c, "POST /_sim/set HTTP/1.1\r\nHost: %s\r\nExpect: %s\r\nContent-Length: %d\r\n\r\n", addr, tc.expect, tc.length); err != nil {
				t.Fatal(err)
			}
			resp := readHTTPReview(t, in, "POST", tc.code)
			if !resp.Close {
				t.Fatal("rejection left an unread request body on a reusable connection")
			}
			if _, err := io.ReadAll(resp.Body); err != nil {
				t.Fatal(err)
			}
			if _, err := in.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("rejected HTTP connection remained open: %v", err)
			}
		})
	}
}

func TestHTTPHeadDoesNotWriteResponseBody(t *testing.T) {
	c, in, addr := reviewHTTP(t)
	if _, err := fmt.Fprintf(c, "HEAD /_sim/state HTTP/1.1\r\nHost: %s\r\n\r\nGET /_sim/state HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", addr, addr); err != nil {
		t.Fatal(err)
	}
	resp := readHTTPReview(t, in, "HEAD", http.StatusNotImplemented)
	const headBody = `{"error": "Unsupported method ('HEAD')"}`
	if resp.ContentLength != int64(len(headBody)) {
		t.Fatalf("HEAD length = %d, want %d", resp.ContentLength, len(headBody))
	}
	// The next status line must follow the HEAD headers immediately, without
	// hidden JSON body bytes before it. ReadResponse would hide such bytes if
	// we checked only resp.Body.
	resp = readHTTPReview(t, in, "GET", http.StatusOK)
	var state struct{ Volume int }
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil || state.Volume != 30 {
		t.Fatalf("GET after HEAD: %+v, %v", state, err)
	}
}
