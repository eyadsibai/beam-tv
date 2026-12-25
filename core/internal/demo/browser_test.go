//go:build linux || darwin

package demo

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSupervisorOwnsBrowserUntilSessionEnds(t *testing.T) {
	s, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec, err := newSupervisor(t.Context(), s, os.Args[0], []string{execTestRun})
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	link, err := exec.startBrowser()
	if err != nil {
		t.Fatal(err)
	}
	second, err := exec.startBrowser()
	if err != nil || second != link {
		t.Fatal("another browser endpoint was opened for the same session")
	}
	address, err := url.Parse(link)
	if err != nil || address.Hostname() != "127.0.0.1" || address.Port() == "" || address.Query().Get("t") == "" {
		t.Fatal("invalid private browser link")
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Get(link)
	if err != nil {
		t.Fatal("private demo link did not open")
	}
	resp.Body.Close()
	if resp.StatusCode != 303 || len(resp.Cookies()) != 1 {
		t.Fatal("demo link did not authenticate")
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+address.Host+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(resp.Cookies()[0])
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "Demo · simulated devices") {
		t.Fatal("demo remote not served")
	}
	if err := exec.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", address.Host)
	if err != nil {
		t.Fatalf("browser listener survived Close: %v", err)
	}
	l.Close()
	if _, err := exec.startBrowser(); err == nil {
		t.Fatal("ended session reopened browser")
	}
}
