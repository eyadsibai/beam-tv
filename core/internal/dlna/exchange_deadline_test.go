package dlna

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	exchangeBudget = 800 * time.Millisecond
	tricklePause   = 150 * time.Millisecond
)

// A raw loopback reply, paced only after one complete HTTP request arrives.
// Every write is much closer than exchangeBudget, but the last of seven
// arrives at least 900 ms after the first. No buffering in http.Server can
// collapse the header writes into one. Cleanup stops the writer and joins it.
type trickledReply struct {
	url     string
	started chan struct{}
	sent    atomic.Int32
	action  string // published before started closes
}

func newTrickledReply(t *testing.T, chunks []string) *trickledReply {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &trickledReply{url: "http://" + ln.Addr().String(), started: make(chan struct{})}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return // cleanup may close the listener before a client arrives
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			t.Errorf("read trickle request: %v", err)
			return
		}
		_, err = io.Copy(io.Discard, req.Body)
		req.Body.Close()
		if err != nil {
			t.Errorf("read trickle request body: %v", err)
			return
		}
		f.action = req.Header.Get("SOAPAction")
		close(f.started)
		for i, chunk := range chunks {
			if i != 0 {
				select {
				case <-stop:
					return
				case <-time.After(tricklePause):
				}
			}
			if _, err := io.WriteString(conn, chunk); err != nil {
				return // the client's deadline may have closed the connection
			}
			f.sent.Add(1)
		}
	}()
	t.Cleanup(func() {
		close(stop)
		ln.Close()
		<-done
	})
	return f
}

func (f *trickledReply) checkStarted(t *testing.T) {
	t.Helper()
	select {
	case <-f.started:
	default:
		t.Fatal("the trickle fixture never got the request")
	}
	if f.sent.Load() == 0 {
		t.Fatal("the trickle fixture never sent a reply")
	}
}

func trickledHeaders() []string {
	return []string{
		"HTTP/1.1 200 OK\r\n", "Content-Type: text/xml\r\n", "X-One: 1\r\n", "X-Two: 2\r\n",
		"X-Three: 3\r\n", "X-Four: 4\r\n", "Content-Length: 2\r\n\r\nok",
	}
}

func trickledBody(status string) []string {
	// Headers take 300 ms, the body a further 600 ms. Each phase takes less
	// than the caller's 800 ms budget by itself, so a fresh timeout on
	// entering the body would also let the exchange run over budget.
	return []string{"HTTP/1.1 " + status + "\r\n", "Content-Type: text/xml\r\n", "Content-Length: 5\r\n\r\na",
		"b", "c", "d", "e"}
}

func TestFetchDeadlineIncludesHeaders(t *testing.T) {
	tv := newTrickledReply(t, trickledHeaders())
	data, err := fetch(context.Background(), "GET", tv.url, nil, nil, exchangeBudget, replyLimit)
	tv.checkStarted(t)
	var ue *urlError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &ue) || err.Error() != "<urlopen error timed out>" {
		t.Fatalf("trickled headers returned %q, %v (%T); want the exchange deadline in urlError", data, err, err)
	}
}

func TestFetchDeadlineIncludesHeadersAndBody(t *testing.T) {
	tv := newTrickledReply(t, trickledBody("200 OK"))
	data, err := fetch(context.Background(), "POST", tv.url, []byte("<x/>"), nil, exchangeBudget, replyLimit)
	tv.checkStarted(t)
	var pe plainError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &pe) || err.Error() != "timed out" {
		t.Fatalf("trickled body returned %q, %v (%T); want the exchange deadline in plainError", data, err, err)
	}
}

func TestFetchDeadlineBoundsHTTPErrorBody(t *testing.T) {
	tv := newTrickledReply(t, trickledBody("500 Internal Server Error"))
	_, err := fetch(context.Background(), "POST", tv.url, []byte("<x/>"), nil, exchangeBudget, replyLimit)
	tv.checkStarted(t)
	var he *httpError
	if !errors.As(err, &he) || he.code != 500 || he.Error() != "HTTP Error 500: Internal Server Error" {
		t.Fatalf("trickled error reply: %v (%T); want the existing HTTP rejection", err, err)
	}
	// The response's status is still the error once its headers arrive, but
	// reading the error's text must stay within the same exchange budget.
	if len(he.body) == 0 || len(he.body) >= len("abcde") || !strings.HasPrefix("abcde", string(he.body)) {
		t.Fatalf("HTTP error body %q; want a partial reply cut off by the deadline", he.body)
	}
}

func TestFetchDeadlineHonorsEarlierContext(t *testing.T) {
	tv := newTrickledReply(t, trickledHeaders())
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	data, err := fetch(ctx, "GET", tv.url, nil, nil, 2*exchangeBudget, replyLimit)
	tv.checkStarted(t)
	var ue *urlError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &ue) || err.Error() != "<urlopen error timed out>" {
		t.Fatalf("parent deadline returned %q, %v (%T)", data, err, err)
	}
}

func TestPlayerPlayUsesOwnExchangeBudget(t *testing.T) {
	// Scale down Play's deliberately longer caller-supplied wait. The same
	// 900 ms reply that exceeds the shorter exchangeBudget must finish.
	tv := newTrickledReply(t, trickledBody("200 OK"))
	p := &Player{ctrl: tv.url}
	if err := p.Play(context.Background(), 2*exchangeBudget); err != nil {
		t.Fatalf("Play with its longer budget: %v", err)
	}
	tv.checkStarted(t)
	if tv.action != `"`+AVT+`#Play"` {
		t.Fatalf("asked for %q, want Play", tv.action)
	}
}

func TestFetchZeroTimeoutKeepsImmediateSocketDeadline(t *testing.T) {
	// Zero has historically meant an immediate socket operation deadline in
	// this transport. An overall budget for positive durations must not
	// turn it into a context with a new meaning (or wait indefinitely).
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok")
	}))
	defer tv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := fetch(ctx, "GET", tv.URL, nil, nil, 0, replyLimit)
	var ue *urlError
	if !errors.As(err, &ue) || err.Error() != "<urlopen error timed out>" || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("zero timeout returned %q, %v (%T); want the immediate socket deadline", data, err, err)
	}
}

func TestFetchDeadlineRejectsNilContext(t *testing.T) {
	// NewRequestWithContext already rejects a nil context as an error. Adding
	// an exchange timeout must not panic before that validation runs.
	var ctx context.Context
	if _, err := fetch(ctx, "GET", "http://127.0.0.1:1", nil, nil, exchangeBudget, replyLimit); err == nil || err.Error() != "net/http: nil Context" {
		t.Fatalf("nil context: %v", err)
	}
}
