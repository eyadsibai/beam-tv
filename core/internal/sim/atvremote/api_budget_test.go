package atvremote

import (
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"
)

// A test can allow exactly one connection to ask what the TV shows, then guarantee the
// next connection is silent before the client sends its restoration request.
func TestAPIBudgetMakesTheNextConnectionSilent(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	set := func(value string) {
		t.Helper()
		if err := s.Set(map[string]json.RawMessage{"api_budget": json.RawMessage(value)}); err != nil {
			t.Fatal(err)
		}
	}
	set("1")
	first := connect(t, s, cert)
	waitFor(t, "the first remote set up", func() bool { return s.State().Connections == 1 })
	second, err := dial(t, s.APIPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second remote admitted", func() bool { return s.State().Admitted == 2 })
	if err := second.c.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if _, err := second.read(); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("the second connection didn't stay silent: %v", err)
	}
	first.send(golden(t, "client-key-dpad-up"))
	waitFor(t, "the first remote still answers", func() bool { return len(s.State().Keys) == 1 })
	set("null") // later commands can connect again
	connect(t, s, cert)
	waitFor(t, "the third remote set up", func() bool { return s.State().Connections == 2 })
	if err := s.Set(map[string]json.RawMessage{"api_budget": json.RawMessage("-1")}); err == nil {
		t.Error("negative connection budget was accepted")
	}
}
