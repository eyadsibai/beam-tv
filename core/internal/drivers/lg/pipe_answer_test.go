package lg

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// buttons are the keys the pointer socket got.
func buttons(pointer *wstest.Server) (keys []string) {
	for _, m := range pointer.Messages() {
		if _, k, ok := strings.Cut(m, "name:"); ok {
			keys = append(keys, strings.TrimSpace(k))
		}
	}
	return keys
}

// A TV whose system takes what it's sent, while its programs hang, is asked before a key whether it's
// there: without an answer the key is dropped, and never comes. Text isn't held up by that.
func TestKeyNeedsAnAnswer(t *testing.T) {
	before := pointerFresh
	pointerFresh = 0
	t.Cleanup(func() { pointerFresh = before })
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	noPeriodicPointerPing(t, time.Minute)
	pointer, opened := pointerPeer(t)
	dropped := make(chan string, 10)
	p := pipeWith(t, pointer, pipeSetup{dropped: func(cmd string) { dropped <- cmd }, heard: func(c *wstest.Conn, text string) {
		var r tvRequest
		if json.Unmarshal([]byte(text), &r); strings.HasSuffix(r.URI, "/insertText") {
			answer(c, r.ID, `{"returnValue":true}`)
		}
	}})
	peer := pointerSession(t, opened)
	answered := 0
	pong := func() { // every ping so far
		pings := slices.DeleteFunc(pointer.Messages(), func(m string) bool { return !strings.HasPrefix(m, "ping:") })
		for ; answered < len(pings); answered++ {
			peer.Frame(wstest.OpPong, true, []byte(strings.TrimPrefix(pings[answered], "ping:")))
		}
	}

	fmt.Fprintln(p.input, "key UP")
	select {
	case <-dropped:
	case <-time.After(10 * time.Second):
		t.Fatal("the key wasn't dropped")
	}
	fmt.Fprintln(p.input, "text a")
	waitUntil(t, "the text", func() bool { return p.sawSSAP("insertText") })
	fmt.Fprintln(p.input, "key DOWN")
	waitUntil(t, "a key that's answered for", func() bool {
		pong()
		if len(buttons(pointer)) == 0 && len(dropped) > 0 { // a slow computer's
			<-dropped
			fmt.Fprintln(p.input, "key DOWN")
		}
		return slices.Contains(buttons(pointer), "DOWN")
	})
	if got := buttons(pointer); slices.Contains(got, "UP") {
		t.Errorf("the TV got %q", got)
	}
}
