package atvremote

import (
	"encoding/json"
	"testing"
)

// A connection to the pair port that only reads the TV's certificate asks nothing: it isn't a
// pairing request, which only a pairing message is. (Beam setup reads which TV is there that
// way, #252.)
func TestPairRequests(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	c, err := dial(t, s.PairPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	c.c.Close()
	waitFor(t, "the connection", func() bool { return s.State().PairConnections == 1 && s.State().PairOpen == 0 })
	if n := s.State().PairRequests; n != 0 {
		t.Errorf("%d pairing requests, reading the certificate", n)
	}
	pair(t, s, cert)
	if st := s.State(); st.PairRequests != 1 || st.PairConnections != 2 {
		t.Errorf("%d pairing requests, %d connections", st.PairRequests, st.PairConnections)
	}
	if err := s.Set(map[string]json.RawMessage{"clear": json.RawMessage("true")}); err != nil {
		t.Fatal(err)
	}
	if n := s.State().PairRequests; n != 0 {
		t.Errorf("cleared: %d pairing requests", n)
	}
}
