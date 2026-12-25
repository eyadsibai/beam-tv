//go:build linux || darwin

package simtest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// keptConnections is the lines of src that use Go's default client or transport, which keep
// connections from one test's simulator to the next one's.
func keptConnections(src string) []string {
	var found []string
	for _, line := range strings.Split(src, "\n") {
		code, _, _ := strings.Cut(line, " // ")
		if strings.HasPrefix(strings.TrimSpace(code), "//") {
			continue
		}
		if defaultClient.MatchString(code) || ownClient.MatchString(code) && !strings.Contains(code, "Transport:") {
			found = append(found, strings.TrimSpace(line))
		}
	}
	return found
}

var (
	defaultClient = regexp.MustCompile(`\bhttp\.(Get|Head|Post|PostForm|DefaultClient|DefaultTransport)\b`)
	ownClient     = regexp.MustCompile(`\bhttp\.Client\{`)
)

// The simulators' tests ask with HTTP, or with a transport of their own.
func TestNoSimulatorTestKeepsConnections(t *testing.T) {
	files, err := filepath.Glob("../*/*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, file := range files {
		if file == filepath.Join("..", "simtest", "client_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		seen[filepath.Base(filepath.Dir(file))] = true
		for _, line := range keptConnections(string(src)) {
			t.Errorf("%s: %s\nuse simtest.HTTP: this one may keep a connection to a simulator that's gone (#802)", file, line)
		}
	}
	for _, sim := range []string{"heos", "lg", "musiccast", "roku", "samsung", "sonos"} {
		if !seen[sim] {
			t.Errorf("%s's tests weren't looked at", sim)
		}
	}
}

func TestKeptConnections(t *testing.T) {
	for code, want := range map[string]bool{
		`resp, err := http.Get("http://x")`:                                    true,
		`resp, err := http.DefaultClient.Do(req)`:                              true,
		`c := &http.Client{Timeout: 10 * time.Second}`:                         true,
		`resp, err := (&http.Client{}).Do(req) // Transport: none`:             true,
		`tr := http.DefaultTransport.(*http.Transport).Clone()`:                true,
		`resp, err := simtest.HTTP.Do(req)`:                                    false,
		`c := &http.Client{Transport: tr, Timeout: 3 * time.Second}`:           false,
		`// http.Get would keep the connection`:                                false,
		`if route.Methods == http.MethodGet || errors.Is(err, http.ErrNoBody)`: false,
	} {
		if got := len(keptConnections(code)) > 0; got != want {
			t.Errorf("%s: %v, want %v", code, got, want)
		}
	}
}
