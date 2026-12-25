package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDemoWebUsesOnlyItsExecutorAndCookie(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	execute := func(_ context.Context, argv []string, input string) (bool, string) {
		mu.Lock()
		calls = append(calls, strings.Join(argv, " ")+"|"+input)
		mu.Unlock()
		switch argv[len(argv)-1] {
		case "--remote-controls":
			if argv[len(argv)-2] != "--json" {
				return false, "missing --json"
			}
			return true, `{"tv":{"id":"demo_tv","backend":"lg","reachable":true,"on":true},"speaker":{"volume":25}}`
		case "--json":
			return true, `[]`
		default:
			return true, ""
		}
	}
	s, key, err := NewDemo(execute, func() any { return map[string]any{"tv_volume": 12, "speaker_volume": 25, "cast_state": "STOPPED"} })
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	base := "http://" + l.Addr().String()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	resp, err := client.Get(base + "/?t=" + key)
	if err != nil {
		t.Fatal("demo link could not be opened")
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if resp.StatusCode != 303 || len(cookies) != 1 || cookies[0].Name == cookie || cookies[0].MaxAge != 0 || !cookies[0].HttpOnly {
		t.Fatal("demo used the live web cookie or persistent pairing")
	}
	other, _, err := NewDemo(execute, func() any { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if other.demo.cookie == s.demo.cookie {
		t.Fatal("demo sessions share a browser cookie")
	}
	call := func(method, path, body string, signed bool) (int, string, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if signed {
			req.AddCookie(cookies[0])
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(b), res.Header
	}
	if status, _, _ := call("POST", "/api/status", "{}", false); status != 403 {
		t.Fatal("unauthenticated observer")
	}
	if status, page, headers := call("GET", "/", "", true); status != 200 || !strings.Contains(page, `data-demo="1"`) || !strings.Contains(page, "Demo · simulated devices") || !strings.Contains(page, "Play sample") || !strings.Contains(headers.Get("Content-Security-Policy"), "font-src 'self'") || strings.Contains(headers.Get("Content-Security-Policy"), "ytimg.com") {
		t.Fatal("demo page lacks identity/controls or allows remote assets")
	}
	if status, body, _ := call("POST", "/api/status", "{}", true); status != 200 || !strings.Contains(body, `"demo_state":{"cast_state":"STOPPED","speaker_volume":25,"tv_volume":12}`) {
		t.Fatalf("actual state projection missing: %d %s", status, body)
	}
	for _, path := range []string{"/send", "/tvs", "/manifest.webmanifest", "/guest", "/guest/owner"} {
		if status, _, _ := call("GET", path, "", true); status != 403 {
			t.Errorf("demo exposed %s: %d", path, status)
		}
	}
	for _, path := range []string{"/api/power", "/api/sleep", "/api/search", "/api/youtube", "/api/link", "/api/use", "/api/scene", "/api/log", "/cast", "/guest", "/guest/owner"} {
		if status, _, _ := call("POST", path, `{}`, true); status != 403 {
			t.Errorf("demo allowed %s: %d", path, status)
		}
	}
	if status, _, _ := call("POST", "/api/cast", `{"cmd":"resync"}`, true); status != 400 {
		t.Error("demo allowed broadcast resync")
	}
	for _, tc := range []struct{ path, body string }{
		{"/api/tvsearch", `{"q":"demo birds"}`},
		{"/api/key", `{"key":"up"}`},
		{"/api/type", `{"text":"demo text","enter":true}`},
		{"/api/demo-sample", `{}`},
		{"/api/cast", `{"cmd":"pause"}`},
	} {
		if status, _, _ := call("POST", tc.path, tc.body, true); status != 200 {
			t.Errorf("demo %s: %d", tc.path, status)
		}
	}
	mu.Lock()
	all := strings.Join(calls, "\n")
	mu.Unlock()
	for _, want := range []string{
		"rimokon -t demo_tv status --json --remote-controls|",
		"rimokon -t demo_tv youtube search --on-tv --stdin|demo birds",
		"rimokon -t demo_tv tv key UP|",
		"rimokon -t demo_tv tv type --enter --stdin|demo text",
		"cast play sample.mp4|",
		"cast pause|",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("executor didn't get %s", want)
		}
	}
	if strings.Contains(all, "pipe") || strings.Contains(all, "resync") {
		t.Fatal("demo bypassed the executor or allowed broadcast")
	}
}

func TestDemoWebRefusesNonLoopbackListener(t *testing.T) {
	s, _, err := NewDemo(func(context.Context, []string, string) (bool, string) { return true, "" }, func() any { return nil })
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.Serve(ctx, l); err == nil {
		t.Fatal("demo served on every interface")
	}
}
