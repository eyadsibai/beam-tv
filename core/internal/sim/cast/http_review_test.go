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
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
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

// Requests with LF and CRLF mixed are accepted by both HTTP parsers used by
// the simulator. The Host observation must not depend on the line endings.
func TestHTTPHeaderLineEndings(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		host       any
	}{
		{"CRLF", "GET /setup/eureka_info HTTP/1.0\r\nHost: localhost\r\n\r\n", "localhost"},
		{"LF", "GET /setup/eureka_info HTTP/1.0\nHost: localhost\n\n", "localhost"},
		{"CRLF then LF", "GET /setup/eureka_info HTTP/1.0\r\nHost: localhost\r\n\n", "localhost"},
		{"LF then CRLF", "GET /setup/eureka_info HTTP/1.0\r\nHost: localhost\n\r\n", "localhost"},
		{"empty Host", "GET /setup/eureka_info HTTP/1.0\r\nHost:\n\r\n", ""},
		{"absent Host", "GET /setup/eureka_info HTTP/1.0\n\r\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := bufio.NewReader(strings.NewReader(tc.wire))
			req, host, err := readRequest(in)
			if err != nil {
				t.Fatal(err)
			}
			if req.URL.Path != "/setup/eureka_info" || host != tc.host {
				t.Fatalf("path %q, Host %#v; want Eureka, %#v", req.URL.Path, host, tc.host)
			}
		})
	}
	// A following request's Host is not part of the absent Host above it.
	in := bufio.NewReader(strings.NewReader("GET /setup/eureka_info HTTP/1.0\n\r\n" +
		"GET /_sim/state HTTP/1.1\r\nHost: later\r\n\r\n"))
	if _, host, err := readRequest(in); err != nil || host != nil {
		t.Fatalf("first request saw next Host: %#v, %v", host, err)
	}
	if req, host, err := readRequest(in); err != nil || host != "later" || req.URL.Path != "/_sim/state" {
		t.Fatalf("next request: %v, Host %#v, %v", req, host, err)
	}
}

func TestHTTPMixedHeadersReplyBeforeNextRequest(t *testing.T) {
	c, in, addr := reviewHTTP(t)
	if _, err := io.WriteString(c, "GET /setup/eureka_info HTTP/1.1\r\nHost: localhost\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// Send nothing more until the first reply. Peeking into a following
	// request would block a client that waits for this one to finish.
	resp := readHTTPReview(t, in, "GET", http.StatusOK)
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := fmt.Fprintf(c, "GET /_sim/state HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", addr); err != nil {
		t.Fatal(err)
	}
	resp = readHTTPReview(t, in, "GET", http.StatusOK)
	var state struct {
		Eureka []struct {
			Host any
			Port int
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Eureka) != 1 || state.Eureka[0].Host != "localhost" || state.Eureka[0].Port != HTTPPort {
		t.Fatalf("Eureka observation: %+v", state.Eureka)
	}
}

func TestHTTPHeaderLimitWithMixedEndings(t *testing.T) {
	const limit = 128
	const prefix = "GET /_sim/state HTTP/1.1\r\nHost: localhost\r\nX-Fill: "
	for _, ending := range []string{"\r\n\r\n", "\n\r\n"} {
		for _, size := range []int{limit, limit + 1} {
			wire := prefix + strings.Repeat("x", size-len(prefix)-len(ending)) + ending
			in := bufio.NewReaderSize(strings.NewReader(wire), limit)
			_, host, err := readRequest(in)
			if size == limit {
				if err != nil || host != "localhost" {
					t.Errorf("header exactly at limit, ending %q: Host %#v, %v", ending, host, err)
				}
			} else if err == nil || err.Error() != "HTTP header too long" {
				t.Errorf("header past limit, ending %q: %v", ending, err)
			}
		}
	}
}

// Check the early-413 branch with no incoming body and, for HEAD, that it
// does not put the JSON bytes on the wire. Never wait for the declared body.
func TestHTTPRejectsOversizedDeclaredBody(t *testing.T) {
	const reply = `{"error": "request body too large"}`
	for _, tc := range []struct{ name, method, expect string }{
		{"POST", "POST", ""}, {"HEAD", "HEAD", ""}, {"HEAD with Expect", "HEAD", "Expect: 100-continue\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in, addr := reviewHTTP(t)
			if _, err := fmt.Fprintf(c, "%s /_sim/set HTTP/1.1\r\nHost: %s\r\n%sContent-Length: %d\r\n\r\n", tc.method, addr, tc.expect, maxHTTPBody+1); err != nil {
				t.Fatal(err)
			}
			resp := readHTTPReview(t, in, tc.method, http.StatusRequestEntityTooLarge)
			if !resp.Close || resp.ContentLength != int64(len(reply)) {
				t.Fatalf("rejection close=%v, length=%d", resp.Close, resp.ContentLength)
			}
			body, err := io.ReadAll(resp.Body)
			want := reply
			if tc.method == "HEAD" {
				want = ""
			}
			if err != nil || string(body) != want {
				t.Fatalf("rejection body %q, %v; want %q", body, err, want)
			}
			if _, err := in.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("extra body bytes or open connection: %v", err)
			}
		})
	}
}

func TestHTTPRejectsOversizedChunkWithoutWaitingForEnd(t *testing.T) {
	c, in, addr := reviewHTTP(t)
	if _, err := fmt.Fprintf(c, "POST /_sim/set HTTP/1.1\r\nHost: %s\r\nExpect: 100-continue\r\nTransfer-Encoding: chunked\r\n\r\n", addr); err != nil {
		t.Fatal(err)
	}
	readHTTPReview(t, in, "POST", http.StatusContinue)
	// The body exceeds the limit even before the end of the incoming chunk.
	// A client waiting for rejection need not send the chunk terminator.
	if _, err := fmt.Fprintf(c, "%x\r\n%s", maxHTTPBody+1, strings.Repeat("x", maxHTTPBody+1)); err != nil {
		t.Fatal(err)
	}
	resp := readHTTPReview(t, in, "POST", http.StatusRequestEntityTooLarge)
	if !resp.Close {
		t.Fatal("oversized chunk left a reusable connection")
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	if _, err := in.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("oversized chunk connection remained open: %v", err)
	}
}
