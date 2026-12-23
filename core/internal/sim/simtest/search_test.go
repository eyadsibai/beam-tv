package simtest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// TestSearchSlowReader: every answer to a search is told, however long the test takes to read
// each. All of them are there once the TV has answered the second search, so a test slowed
// between reads (a loaded CI runner, -race) must still find the rest: #348, where the Samsung
// simulator's fifth answer to a search went missing.
func TestSearchSlowReader(t *testing.T) {
	Turn(t)
	var ssdp *simkit.SSDP
	var host string
	err := simkit.OwnHost(func(h string) (err error) {
		host = h
		ssdp, err = simkit.ListenSSDP(h, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ssdp.Close)
	var answers []simkit.SSDPAnswer
	for i := range 5 {
		answers = append(answers, simkit.SSDPAnswer{ST: fmt.Sprintf("urn:test:service:S%d:1", i), Location: "http://x/", USN: "uuid:u"})
	}
	ssdp.Serve("test", answers...)

	readPause = func() { time.Sleep(60 * time.Millisecond) }
	t.Cleanup(func() { readPause = nil })
	p := &player{t: t, host: host, said: map[string]int{}, random: map[string][]string{},
		names: strings.NewReplacer(host, "HOST")}
	p.search("M-SEARCH * HTTP/1.1\r\nST: ssdp:all\r\n\r\n")
	if got := strings.Count(p.out.String(), "HOST:1900: "); got != 5 {
		t.Errorf("%d answers of 5:\n%s", got, p.out.String())
	}
}
